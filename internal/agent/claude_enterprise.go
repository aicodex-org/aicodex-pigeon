package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/tidwall/gjson"
	"github.com/tidwall/jsonc"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/edit"
	"github.com/yetone/magpie/internal/filelock"
	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/settings"
	"github.com/yetone/magpie/internal/steady"
)

var errClaudeEnterpriseActive = errors.New("Disconnect the enterprise model before changing the Agent's ordinary routing")

// claudeEnterpriseRestore only keeps fields the enrollment changes. Its
// machine-local file stays beside the Agent keys and out of synced settings.
type claudeEnterpriseRestore struct {
	Path       string                     `json:"path"`
	Created    bool                       `json:"created,omitempty"`
	HadEnv     bool                       `json:"hadEnv,omitempty"`
	Previous   map[string]json.RawMessage `json:"previous,omitempty"`
	ProviderID string                     `json:"providerId,omitempty"`
}

func (a *Agent) claudeEnterpriseLocal() bool {
	return (a.ID == "claude" || a.ID == ccHahaID) && a.WSL == "" && a.Path != ""
}

func claudeEnterpriseStatePath(id string) string {
	return filepath.Join(settings.Dir(), id+"-enterprise.json")
}

func (a *Agent) claudeEnterpriseConfigPath() string {
	if home, err := os.UserHomeDir(); err == nil {
		if rel, err := filepath.Rel(home, a.Path); err == nil && filepath.IsLocal(rel) {
			return filepath.Join("~", rel)
		}
	}
	return a.Path
}

func (a *Agent) readClaudeEnterpriseRestore() (*claudeEnterpriseRestore, error) {
	raw, err := os.ReadFile(claudeEnterpriseStatePath(a.ID))
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var saved claudeEnterpriseRestore
	if err := json.Unmarshal(raw, &saved); err != nil {
		return nil, err
	}
	if saved.Path != a.claudeEnterpriseConfigPath() || a.ID == ccHahaID && saved.ProviderID == "" {
		return nil, errors.New("The Agent configuration path changed after enterprise enrollment")
	}
	return &saved, nil
}

// HasClaudeEnterpriseConnection reports whether an enrollment has a restore
// record, including one whose config or provider now needs attention.
func (a *Agent) HasClaudeEnterpriseConnection() bool {
	if !a.claudeEnterpriseLocal() {
		return false
	}
	_, err := os.Stat(claudeEnterpriseStatePath(a.ID))
	return !os.IsNotExist(err)
}

// ClaudeEnterpriseModels lists the selected-model grants that can be used
// through the local Messages endpoint.
func (a *Agent) ClaudeEnterpriseModels() []Option {
	if !a.claudeEnterpriseLocal() || !workBuddyEnterpriseBase(gateway.URL()) {
		return nil
	}
	var out []Option
	for _, e := range workBuddyEnterpriseEntries(a.ID) {
		if strings.ContainsAny(e.ID, "*?[]\\") || strings.IndexFunc(e.ID, func(r rune) bool {
			return unicode.IsSpace(r) || unicode.IsControl(r)
		}) >= 0 {
			continue
		}
		out = append(out, Option{Value: e.ID, Ref: e.ID, Label: e.PlainName(), Icon: e.Provider.Icon})
	}
	return out
}

func (a *Agent) ClaudeEnterpriseSelection() []string {
	if !a.HasClaudeEnterpriseConnection() {
		return nil
	}
	key, err := access.AgentKey(a.ID)
	if err != nil {
		return nil
	}
	return slices.Clone(key.Models)
}

func claudeEnterpriseEndpoint(id, endpoint string) bool {
	base, ok := strings.CutSuffix(endpoint, "/agent/"+id)
	return ok && workBuddyEnterpriseBase(base)
}

func claudeEnterpriseDoc(path string) ([]byte, gjson.Result, error) {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil, gjson.Result{}, nil
	}
	if err != nil {
		return nil, gjson.Result{}, err
	}
	if !info.Mode().IsRegular() || edit.IsHardLink(path) {
		return nil, gjson.Result{}, errors.New("Enterprise enrollment requires a local Agent configuration file without links")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, gjson.Result{}, err
	}
	plain := jsonc.ToJSON(edit.TrimBOM(raw))
	doc := gjson.ParseBytes(plain)
	if !json.Valid(plain) || !doc.IsObject() {
		return nil, gjson.Result{}, errors.New("The Agent configuration could not be read as a JSON object")
	}
	return raw, doc, nil
}

func (a *Agent) lockClaudeEnterprise() (func(), error) {
	unlock, held := filelock.Lock(claudeEnterpriseStatePath(a.ID)+".lock", filelock.Wait)
	if !held {
		return nil, errors.New("Cannot lock the Agent's enterprise enrollment")
	}
	return unlock, nil
}

// ConnectClaudeEnterprise chooses one exact model for coding, the tier
// aliases and helper calls. The Pigeon-managed key is published with the
// local config and access rolls back a grant when the writer fails.
func (a *Agent) ConnectClaudeEnterprise(refs []string) (c Connection, err error) {
	base := gateway.URL()
	if !a.claudeEnterpriseLocal() || !workBuddyEnterpriseBase(base) {
		return c, &UnavailableModelsError{Said: "Enterprise models require a gateway on this computer's loopback address."}
	}
	if len(refs) != 1 || !slices.ContainsFunc(a.ClaudeEnterpriseModels(), func(o Option) bool { return o.Ref == refs[0] }) {
		return c, &UnavailableModelsError{Said: "Choose one available enterprise model for this Agent."}
	}
	if err = a.checkMagpieOwnership(); err != nil {
		return c, err
	}
	defer func() { a.rewired(err) }()
	unlock, err := a.lockClaudeEnterprise()
	if err != nil {
		return c, err
	}
	defer unlock()
	if a.ID == "claude" {
		if err := claudeEnterpriseOverrides(a.Path); err != nil {
			return c, err
		}
	}
	raw, doc, err := claudeEnterpriseDoc(a.Path)
	if err != nil {
		return c, err
	}
	state, err := a.readClaudeEnterpriseRestore()
	if err != nil {
		return c, err
	}
	old, err := access.AgentKey(a.ID)
	if err != nil {
		return c, err
	}
	isNew := state == nil
	if isNew {
		state, err = a.claudeEnterpriseBackup(doc, raw == nil)
		if err != nil {
			return c, err
		}
	} else if old.Secret == "" || !a.claudeEnterpriseOwns(doc, state, old.Secret) {
		return c, errClaudeEnterpriseActive
	}
	stateFile := claudeEnterpriseStatePath(a.ID)
	write := func(secret string) error {
		out, err := a.claudeEnterprisePatch(raw, doc, state, base+"/agent/"+a.ID, refs[0], secret)
		if err != nil {
			return err
		}
		if isNew {
			saved, err := json.Marshal(state)
			if err != nil {
				return err
			}
			if err := steady.WriteFile(stateFile, saved, 0o600); err != nil {
				return err
			}
		}
		if err := a.publishClaudeEnterprise(raw, out, base); err != nil {
			if isNew {
				return errors.Join(err, os.Remove(stateFile))
			}
			return err
		}
		return nil
	}
	if err := access.EnsureAgentKey(a.ID, refs, write); err != nil {
		return c, err
	}
	return Connection{How: "enterprise", Field: "model", Value: refs[0]}, nil
}

func (a *Agent) publishClaudeEnterprise(original, out []byte, base string) error {
	cur, _, err := claudeEnterpriseDoc(a.Path)
	if err != nil {
		return err
	}
	if !bytes.Equal(cur, original) || (cur == nil) != (original == nil) || (base != "" && base != gateway.URL()) {
		return errors.New("The Agent configuration or gateway changed while saving enterprise enrollment")
	}
	if out == nil {
		if cur == nil {
			return nil
		}
		return os.Remove(a.Path)
	}
	if cur == nil {
		if err := os.MkdirAll(filepath.Dir(a.Path), 0o700); err != nil {
			return err
		}
		return steady.WriteFile(a.Path, out, 0o600)
	}
	if base != "" {
		info, err := os.Stat(a.Path)
		if err != nil {
			return err
		}
		if info.Mode().Perm()&0o077 != 0 {
			return steady.WriteFile(a.Path, out, 0o600)
		}
	}
	if bytes.Equal(cur, out) {
		return nil
	}
	return edit.WriteAtomic(a.Path, out)
}

func (a *Agent) claudeEnterpriseOwns(doc gjson.Result, saved *claudeEnterpriseRestore, secret string) bool {
	if a.ID == ccHahaID {
		entry := ccHahaEnterpriseEntry(doc, saved.ProviderID)
		return entry.Get("apiKey").String() == secret && claudeEnterpriseEndpoint(a.ID, entry.Get("baseUrl").String())
	}
	return doc.Get("env.ANTHROPIC_AUTH_TOKEN").String() == secret &&
		claudeEnterpriseEndpoint(a.ID, doc.Get("env.ANTHROPIC_BASE_URL").String())
}

func claudeEnterpriseSettings(endpoint, model, secret string) []edit.KV {
	set := []edit.KV{
		{Path: "model", Value: model},
		{Path: "env.ANTHROPIC_BASE_URL", Value: endpoint},
		{Path: "env.ANTHROPIC_AUTH_TOKEN", Value: secret},
		{Path: "env.ANTHROPIC_API_KEY", Value: ""},
	}
	for _, name := range claudeModelEnv {
		set = append(set, edit.KV{Path: "env." + name, Value: model})
	}
	return set
}

func claudeEnterpriseOverrides(path string) error {
	at := here("")
	if why := claudeCloud(at, path); why != "" {
		return errors.New(why)
	}
	managed := claudeManagedAt(at)
	for _, kv := range claudeEnterpriseSettings("", "", "") {
		if _, exists := edit.GetJSONRaw(managed, kv.Path); exists {
			return errors.New("Claude Code's managed settings override the enterprise endpoint or model")
		}
	}
	return nil
}

func (a *Agent) claudeEnterpriseBackup(doc gjson.Result, created bool) (*claudeEnterpriseRestore, error) {
	saved := &claudeEnterpriseRestore{Path: a.claudeEnterpriseConfigPath(), Created: created, Previous: map[string]json.RawMessage{}}
	if a.ID == ccHahaID {
		if created && isFile(filepath.Join(filepath.Dir(filepath.Dir(a.Path)), "providers.json")) {
			return nil, errors.New("Open cc-haha once to migrate its providers before connecting an enterprise model")
		}
		if !created && !doc.Get("providers").IsArray() {
			return nil, errors.New("cc-haha's provider list could not be read")
		}
		saved.ProviderID = ccHahaNewID(doc.Get("providers").Array(), "pigeon-enterprise")
		if active := doc.Get("activeId"); active.Exists() {
			saved.Previous["activeId"] = json.RawMessage(active.Raw)
		}
		return saved, nil
	}
	if env := doc.Get("env"); env.Exists() {
		if !env.IsObject() {
			return nil, errors.New("Claude Code's env settings could not be read")
		}
		saved.HadEnv = true
	}
	for _, kv := range claudeEnterpriseSettings("", "", "") {
		if value := doc.Get(kv.Path); value.Exists() {
			saved.Previous[kv.Path] = json.RawMessage(value.Raw)
		}
	}
	return saved, nil
}

func ccHahaEnterpriseEntry(doc gjson.Result, id string) gjson.Result {
	for _, entry := range doc.Get("providers").Array() {
		if entry.Get("id").String() == id {
			return entry
		}
	}
	return gjson.Result{}
}

func (a *Agent) claudeEnterprisePatch(raw []byte, doc gjson.Result, saved *claudeEnterpriseRestore, endpoint, model, secret string) ([]byte, error) {
	if a.ID == "claude" {
		return edit.PatchJSON(raw, claudeEnterpriseSettings(endpoint, model, secret), nil)
	}
	providers := doc.Get("providers").Array()
	entry := map[string]json.RawMessage{}
	cur := ccHahaEnterpriseEntry(doc, saved.ProviderID)
	if cur.Exists() {
		if err := json.Unmarshal([]byte(cur.Raw), &entry); err != nil {
			return nil, err
		}
	} else {
		putJSON(entry, "id", saved.ProviderID)
		putJSON(entry, "name", "Pigeon Enterprise")
		putJSON(entry, "toolSearchEnabled", false)
	}
	// cc-haha refreshes a Magpie preset with its own address and
	// default key. A custom provider keeps the scoped config.
	putJSON(entry, "presetId", "custom")
	putJSON(entry, "baseUrl", endpoint)
	putJSON(entry, "apiKey", secret)
	putJSON(entry, "apiFormat", "anthropic")
	putJSON(entry, "runtimeKind", "anthropic_compatible")
	models := map[string]string{"main": model}
	for _, tier := range ccHahaTiers {
		models[tier] = model
	}
	putJSON(entry, "models", models)
	updated, err := json.Marshal(entry)
	if err != nil {
		return nil, err
	}
	list := make([]json.RawMessage, 0, len(providers)+1)
	for _, provider := range providers {
		value := json.RawMessage(provider.Raw)
		if provider.Get("id").String() == saved.ProviderID {
			value = updated
		}
		list = append(list, value)
	}
	if !cur.Exists() {
		list = append(list, updated)
	}
	changes := []edit.KV{
		{Path: "providers", Value: list},
		{Path: "activeId", Value: saved.ProviderID},
		{Path: "providerOrder", Value: ccHahaOrder(doc, providers, saved.ProviderID)},
	}
	if raw == nil {
		changes = append(changes, edit.KV{Path: "schemaVersion", Value: ccHahaSchema})
	}
	return edit.PatchJSON(raw, changes, nil)
}

func (a *Agent) restoreClaudeEnterprise(raw []byte, doc gjson.Result, saved *claudeEnterpriseRestore, key access.Key) error {
	if a.ID == ccHahaID {
		return a.restoreCcHahaEnterprise(raw, doc, saved, key.Secret)
	}
	owned := a.claudeEnterpriseOwns(doc, saved, key.Secret)
	var set []edit.KV
	var del []string
	if owned {
		endpoint := doc.Get("env.ANTHROPIC_BASE_URL").String()
		for _, kv := range claudeEnterpriseSettings(endpoint, key.Models[0], key.Secret) {
			if !sameJSON(doc.Get(kv.Path).Raw, kv.Value) {
				continue // a value Claude Code or its user changed
			}
			if before := saved.Previous[kv.Path]; before != nil {
				set = append(set, edit.KV{Path: kv.Path, Value: before})
			} else {
				del = append(del, kv.Path)
			}
		}
	} else if doc.Get("env.ANTHROPIC_AUTH_TOKEN").String() == key.Secret {
		// The endpoint changed. Remove the scoped key without restoring a
		// previous credential against an endpoint the user just chose.
		del = append(del, "env.ANTHROPIC_AUTH_TOKEN")
	}
	out, err := edit.PatchJSON(raw, set, del)
	if err != nil {
		return err
	}
	after := gjson.ParseBytes(jsonc.ToJSON(edit.TrimBOM(out)))
	if env := after.Get("env"); !saved.HadEnv && env.IsObject() && len(env.Map()) == 0 {
		out, err = edit.PatchJSON(out, nil, []string{"env"})
		if err != nil {
			return err
		}
		after = gjson.ParseBytes(jsonc.ToJSON(edit.TrimBOM(out)))
	}
	if saved.Created && len(after.Map()) == 0 {
		out = nil
	}
	return a.publishClaudeEnterprise(raw, out, "")
}

func (a *Agent) restoreCcHahaEnterprise(raw []byte, doc gjson.Result, saved *claudeEnterpriseRestore, secret string) error {
	entry := ccHahaEnterpriseEntry(doc, saved.ProviderID)
	if !entry.Exists() || entry.Get("apiKey").String() != secret {
		return nil
	}
	providers := doc.Get("providers").Array()
	list := make([]json.RawMessage, 0, len(providers)-1)
	for _, provider := range providers {
		if provider.Get("id").String() != saved.ProviderID {
			list = append(list, json.RawMessage(provider.Raw))
		}
	}
	set := []edit.KV{{Path: "providers", Value: list}}
	var del []string
	if doc.Get("providerOrder").IsArray() {
		var order []string
		for _, id := range doc.Get("providerOrder").Array() {
			if id.String() != saved.ProviderID {
				order = append(order, id.String())
			}
		}
		set = append(set, edit.KV{Path: "providerOrder", Value: order})
	}
	if doc.Get("activeId").String() == saved.ProviderID {
		prior := saved.Previous["activeId"]
		priorID := gjson.ParseBytes(prior)
		switch {
		case prior == nil:
			del = append(del, "activeId")
		case priorID.Type == gjson.Null || ccHahaEnterpriseEntry(doc, priorID.String()).Exists():
			set = append(set, edit.KV{Path: "activeId", Value: prior})
		default:
			set = append(set, edit.KV{Path: "activeId", Value: nil})
		}
	}
	out, err := edit.PatchJSON(raw, set, del)
	if err != nil {
		return err
	}
	if saved.Created && len(list) == 0 {
		var extra bool
		doc.ForEach(func(k, _ gjson.Result) bool {
			extra = !slices.Contains([]string{"schemaVersion", "providers", "activeId", "providerOrder"}, k.String())
			return !extra
		})
		if !extra {
			out = nil
		}
	}
	return a.publishClaudeEnterprise(raw, out, "")
}

func (a *Agent) claudeEnterpriseCheck() string {
	state, err := a.readClaudeEnterpriseRestore()
	if err != nil || state == nil {
		return "The enterprise Agent enrollment could not be read"
	}
	key, err := access.AgentKey(a.ID)
	if err != nil || len(key.Models) != 1 {
		return "The local enterprise Agent key could not be read"
	}
	_, doc, err := claudeEnterpriseDoc(a.Path)
	if err != nil || !a.claudeEnterpriseOwns(doc, state, key.Secret) {
		return "The Agent's enterprise configuration changed outside Pigeon"
	}
	endpoint := gateway.URL() + "/agent/" + a.ID
	model := key.Models[0]
	const changed = "The Agent's enterprise model or gateway changed. Select its enterprise model again in Pigeon."
	if a.ID == ccHahaID {
		entry := ccHahaEnterpriseEntry(doc, state.ProviderID)
		if doc.Get("activeId").String() != state.ProviderID {
			return "The enterprise provider is no longer selected in cc-haha"
		}
		if entry.Get("baseUrl").String() != endpoint || entry.Get("models.main").String() != model ||
			entry.Get("presetId").String() != "custom" || slices.ContainsFunc(ccHahaTiers, func(tier string) bool {
			return entry.Get("models."+tier).String() != model
		}) {
			return changed
		}
		return ""
	}
	for _, kv := range claudeEnterpriseSettings(endpoint, model, key.Secret) {
		if current := doc.Get(kv.Path); !current.Exists() || current.String() != kv.Value {
			return changed
		}
	}
	return ""
}

// reapplyClaudeEnterprise restores the explicit selection on a new loopback
// port without replacing its key or turning a temporary catalog failure
// into a switch to an ordinary model.
func (a *Agent) reapplyClaudeEnterprise() error {
	base := gateway.URL()
	if !workBuddyEnterpriseBase(base) {
		return &UnavailableModelsError{Said: "Enterprise models require a gateway on this computer's loopback address."}
	}
	unlock, err := a.lockClaudeEnterprise()
	if err != nil {
		return err
	}
	defer unlock()
	state, err := a.readClaudeEnterpriseRestore()
	if err != nil {
		return err
	}
	key, err := access.AgentKey(a.ID)
	if err != nil {
		return err
	}
	raw, doc, err := claudeEnterpriseDoc(a.Path)
	if err != nil {
		return err
	}
	if state == nil || len(key.Models) != 1 || !a.claudeEnterpriseOwns(doc, state, key.Secret) {
		return errors.New("The Agent's enterprise configuration changed outside Pigeon")
	}
	out, err := a.claudeEnterprisePatch(raw, doc, state, base+"/agent/"+a.ID, key.Models[0], key.Secret)
	if err != nil {
		return err
	}
	return a.publishClaudeEnterprise(raw, out, base)
}

// DisconnectClaudeEnterprise returns the earlier settings around the
// managed model and revokes the dedicated credential, including for a
// config the caller has removed or switched away from.
func (a *Agent) DisconnectClaudeEnterprise() (err error) {
	if !a.claudeEnterpriseLocal() {
		return nil
	}
	defer func() { a.rewired(err) }()
	unlock, err := a.lockClaudeEnterprise()
	if err != nil {
		return err
	}
	defer unlock()
	state, err := a.readClaudeEnterpriseRestore()
	if err != nil {
		return err
	}
	key, err := access.AgentKey(a.ID)
	if err != nil {
		return err
	}
	if state == nil {
		return access.DeleteAgentKey(a.ID)
	}
	raw, doc, err := claudeEnterpriseDoc(a.Path)
	if err != nil {
		return err
	}
	settingsFile := filepath.Join(filepath.Dir(a.Path), "settings.json")
	paths := []string{a.Path}
	if a.ID == ccHahaID {
		paths = append(paths, settingsFile)
	}
	if err := edit.Atomically(func() error {
		if raw != nil && key.Secret != "" {
			if err := a.restoreClaudeEnterprise(raw, doc, state, key); err != nil {
				return err
			}
			if a.ID == ccHahaID {
				if err := ccHahaSettingsOff(settingsFile, state.ProviderID); err != nil {
					return err
				}
			}
		}
		return access.DeleteAgentKey(a.ID)
	}, paths...); err != nil {
		return err
	}
	return os.Remove(claudeEnterpriseStatePath(a.ID))
}
