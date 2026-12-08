package agent

import (
	"bytes"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/catalog"
	"github.com/yetone/magpie/internal/edit"
	"github.com/yetone/magpie/internal/filememo"
	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/steady"
)

var (
	errWorkBuddyEnterpriseLocal     = &UnavailableModelsError{Said: "WorkBuddy enterprise models require a gateway on this computer's loopback address."}
	errWorkBuddyEnterpriseSelection = &UnavailableModelsError{Said: "Choose at least one available enterprise model for WorkBuddy."}
)

func workBuddyEnterpriseBase(base string) bool {
	u, err := url.Parse(base)
	return err == nil && u.Scheme == "http" && u.User == nil && u.Port() != "" && magpieLoopback(u.Hostname()) &&
		u.Path == "" && u.RawQuery == "" && !u.ForceQuery && u.Fragment == ""
}

// WorkBuddyEnterpriseModels returns the exact enterprise references that
// WorkBuddy can send to Pigeon over Chat Completions. Pigeon translates to
// Responses when that is the provider's only supported OpenAI protocol.
func (a *Agent) WorkBuddyEnterpriseModels() []Option {
	if !buddyDesktop(a.ID) || !workBuddyEnterpriseBase(gateway.URL()) {
		return nil
	}
	var options []Option
	for _, e := range workBuddyEnterpriseEntries(a.ID) {
		options = append(options, Option{Value: e.ID, Ref: e.ID, Label: e.PlainName(), Icon: e.Provider.Icon})
	}
	return options
}

func workBuddyEnterpriseEntries(agent string) []provider.Entry {
	shown, _ := provider.CatalogFor(agent)
	return slices.DeleteFunc(shown, func(e provider.Entry) bool {
		if e.Group != "" || e.Provider == nil || !provider.IsAICodexGatewayRef(e.ID) ||
			strings.ContainsAny(e.ID, "*?[") || !e.Provider.AICodexModelAuthorized(e.Model) {
			return true
		}
		apis := e.Provider.APIs(e.Model)
		return !slices.Contains(apis, provider.Chat) && !slices.Contains(apis, provider.Responses)
	})
}

// WorkBuddyEnterpriseHandoff reports whether a backed-up migration of the
// shared WorkBuddy configuration is possible, even with no ordinary models.
func (a *Agent) WorkBuddyEnterpriseHandoff() bool {
	return a.workbuddyHandoffReady() && workBuddyEnterpriseBase(gateway.URL())
}

// WorkBuddyEnterpriseSelection returns the configured model refs without
// exposing the local caller key. It keeps the selection visible while a
// provider is disabled or its account's entitlement refresh is pending.
func (a *Agent) WorkBuddyEnterpriseSelection() []string {
	if !buddyDesktop(a.ID) {
		return nil
	}
	key, err := access.AgentKey(a.ID)
	if err != nil || key.ID == "" {
		return nil
	}
	d, err := workbuddyRead(a.Path)
	if err != nil || readWorkBuddyWiring(d, a.ID, gateway.TokenFor(a.ID)).owned {
		return nil
	}
	if !slices.ContainsFunc(d.models, func(raw json.RawMessage) bool {
		e, _ := workbuddyMine(raw)
		return slices.Contains(key.Models, e.ID) && buddyPigeonModel(e, a.ID) && (e.APIKey == key.Secret || e.encryptedKey())
	}) {
		return nil
	}
	return slices.Clone(key.Models)
}

// revokeOrphanWorkBuddyKey is used when the user's agent config disappeared
// or was switched back to Magpie. Recheck under the same lock as enrollment.
func (a *Agent) revokeOrphanWorkBuddyKey() error {
	if !buddyDesktop(a.ID) {
		return nil
	}
	buddyWriteMu.Lock()
	defer buddyWriteMu.Unlock()
	if a.Wired() {
		return nil
	}
	key, err := access.AgentKey(a.ID)
	if err != nil || key.ID == "" {
		return err
	}
	return access.DeleteAgentKey(a.ID)
}

// ConnectWorkBuddyEnterprise installs only the explicit enterprise grants
// selected by the user. The upstream login stays in Pigeon.
func (a *Agent) ConnectWorkBuddyEnterprise(refs []string, handoff bool) (c Connection, err error) {
	if !buddyDesktop(a.ID) || !workBuddyEnterpriseBase(gateway.URL()) {
		return Connection{}, errWorkBuddyEnterpriseLocal
	}
	defer func() { a.rewired(err) }()
	buddyWriteMu.Lock()
	defer buddyWriteMu.Unlock()
	base := gateway.URL()
	if !workBuddyEnterpriseBase(base) {
		return Connection{}, errWorkBuddyEnterpriseLocal
	}
	file, err := readWorkBuddyEnterpriseFile(a.Path)
	if err != nil {
		return Connection{}, err
	}
	mine := readWorkBuddyWiring(file.doc, a.ID, gateway.TokenFor(a.ID), keyAt(base))
	if mine.owned && !handoff {
		return Connection{}, &MagpieOwnershipError{Agent: a.Name, Handoff: mine.transferable && workbuddyHandoffDestination(base)}
	}
	if handoff && (!mine.transferable || !workbuddyHandoffDestination(base)) {
		return Connection{}, errWorkBuddyHandoffUnsafe
	}
	listed := workBuddyEnterpriseEntries(a.ID)
	if len(refs) == 0 {
		return Connection{}, errWorkBuddyEnterpriseSelection
	}
	for _, ref := range refs {
		if !slices.ContainsFunc(listed, func(e provider.Entry) bool { return e.ID == ref }) {
			return Connection{}, errWorkBuddyEnterpriseSelection
		}
	}
	serving, allowed := workBuddyScopedModels(file.doc, a.ID, refs, listed)
	if err := access.EnsureAgentKey(a.ID, refs, func(secret string) error {
		return buddyWriteDoc(a.Path, a.ID, true, place{}, file.doc, serving, buddyWriteOptions{
			base: base, enterpriseKey: secret, enterpriseModels: allowed,
			write: func(data []byte) error { return file.write(base, data, handoff) },
		})
	}); err != nil {
		return Connection{}, err
	}
	record(a.ID, "provider", magpieID)
	forget(a.ID+disconnectedKey, a.ID+".connect.was")
	return Connection{How: "magpie", Field: "provider", Value: magpieID}, nil
}

func syncWorkBuddyEnterprise(path, agent string, key access.Key) error {
	base := gateway.URL()
	if !workBuddyEnterpriseBase(base) || key.Off {
		return nil
	}
	file, err := readWorkBuddyEnterpriseFile(path)
	if err != nil {
		return err
	}
	if !file.doc.wired(agent) || readWorkBuddyWiring(file.doc, agent, gateway.TokenFor(agent), keyAt(base)).owned {
		return nil
	}
	models, authorized := workBuddyScopedModels(file.doc, agent, key.Models, workBuddyEnterpriseEntries(agent))
	unavailable := make(map[string]bool)
	for _, ref := range key.Models {
		if !authorized[ref] {
			unavailable[ref] = true
		}
	}
	return buddyWriteDoc(path, agent, true, place{}, file.doc, models, buddyWriteOptions{
		base: base, enterpriseKey: key.Secret, enterpriseModels: authorized, keepUnavailable: unavailable,
		write: func(data []byte) error { return file.write(base, data, false) },
	})
}

func workBuddyScopedModels(d workbuddyDoc, agent string, refs []string, listed []provider.Entry) ([]catalog.Model, map[string]bool) {
	selected := slices.DeleteFunc(slices.Clone(listed), func(e provider.Entry) bool { return !slices.Contains(refs, e.ID) })
	models := modelsFromEntries(agent, selected)
	authorized := make(map[string]bool, len(models))
	for _, model := range models {
		authorized[model.ID] = true
	}
	if d.hasWorkBuddyOrdinary(agent) {
		models = slices.Concat(sharedModels(agent), models)
	}
	return models, authorized
}

func (d workbuddyDoc) hasWorkBuddyOrdinary(agent string) bool {
	return slices.ContainsFunc(d.models, func(raw json.RawMessage) bool {
		e, magpie := workbuddyMine(raw)
		return !provider.IsAICodexGatewayRef(e.ID) && (magpie || buddyPigeonModel(e, agent))
	})
}

type workBuddyEnterpriseFile struct {
	path string
	info os.FileInfo
	raw  []byte
	doc  workbuddyDoc
}

func readWorkBuddyEnterpriseFile(path string) (workBuddyEnterpriseFile, error) {
	s := workBuddyEnterpriseFile{path: path}
	st, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if !st.Mode().IsRegular() || edit.IsHardLink(path) {
		return s, errWorkBuddyHandoffUnsafe
	}
	s.info = st
	s.raw, err = os.ReadFile(path)
	if err != nil {
		return s, err
	}
	s.doc, err = workbuddyParse(edit.TrimBOM(s.raw))
	return s, err
}

func (s workBuddyEnterpriseFile) unchanged(base string) error {
	if gateway.URL() != base {
		return errWorkBuddyHandoffChanged
	}
	st, err := os.Lstat(s.path)
	if s.info == nil && os.IsNotExist(err) {
		return nil
	}
	if err != nil || s.info == nil || !os.SameFile(s.info, st) || edit.IsHardLink(s.path) {
		return errWorkBuddyHandoffChanged
	}
	data, err := os.ReadFile(s.path)
	if err != nil || !bytes.Equal(data, s.raw) {
		return errWorkBuddyHandoffChanged
	}
	return nil
}

func (s workBuddyEnterpriseFile) write(base string, data []byte, backup bool) error {
	if err := s.unchanged(base); err != nil {
		return err
	}
	if backup {
		if err := backupWorkBuddyHandoff(s.path, s.raw); err != nil {
			return err
		}
		if err := s.unchanged(base); err != nil {
			return err
		}
	}
	if plain := edit.TrimBOM(s.raw); len(plain) != len(s.raw) {
		data = slices.Concat(s.raw[:len(s.raw)-len(plain)], data)
	}
	if s.info != nil && s.info.Mode().Perm()&0o077 == 0 && bytes.Equal(s.raw, data) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	if err := steady.WriteFile(s.path, data, 0o600); err != nil {
		return err
	}
	filememo.Forget()
	return nil
}
