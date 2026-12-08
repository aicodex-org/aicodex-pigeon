package agent

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/jsonc"
	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/edit"
	"github.com/yetone/magpie/internal/filelock"
	"github.com/yetone/magpie/internal/filememo"
	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
	"github.com/yetone/magpie/internal/steady"
)

const (
	devEcoEnterpriseProvider = "pigeon-enterprise"
	devEcoEnterpriseBlock    = "provider." + devEcoEnterpriseProvider
	devEcoEnterpriseName     = "Pigeon Enterprise"
	devEcoEnterpriseRoute    = "/agent/deveco/v1"
)

var (
	errDevEcoEnterpriseLocal     = &UnavailableModelsError{Said: "DevEco enterprise models require a gateway on this computer's loopback address."}
	errDevEcoEnterpriseSelection = &UnavailableModelsError{Said: "Choose at least one available enterprise model for DevEco Code."}
	errDevEcoEnterpriseConflict  = errors.New("DevEco Code already has a provider named pigeon-enterprise")
	errDevEcoEnterpriseConfig    = errors.New("DevEco Code's enterprise provider needs a regular, readable JSON or JSONC configuration file")
	errDevEcoEnterpriseChanged   = errors.New("DevEco Code's configuration changed. Reopen the enterprise model picker and try again.")
)

// DevEcoEnterpriseModels lists only exact enterprise models usable over
// DevEco Code's OpenAI-compatible Chat Completions provider.
func (a *Agent) DevEcoEnterpriseModels() []Option {
	if a.ID != "deveco" || !workBuddyEnterpriseBase(gateway.URL()) || a.ManagedByMagpie() {
		return nil
	}
	var out []Option
	for _, entry := range workBuddyEnterpriseEntries(a.ID) {
		out = append(out, Option{Value: entry.ID, Ref: entry.ID, Label: entry.PlainName(), Icon: entry.Provider.Icon})
	}
	return out
}

// DevEcoEnterpriseSelection keeps a grant visible even if the DevEco
// configuration is later moved, so it can still be revoked in Pigeon.
func (a *Agent) DevEcoEnterpriseSelection() []string {
	if a.ID != "deveco" {
		return nil
	}
	if key, err := access.AgentKey(a.ID); err == nil && key.ID != "" {
		return slices.Clone(key.Models)
	}
	if name, _ := edit.GetJSON(a.Path, devEcoEnterpriseBlock+".name"); name != devEcoEnterpriseName {
		return nil
	}
	config, err := readDevEcoEnterpriseConfig(a.Path)
	if err != nil || !config.ownsProvider() {
		return nil
	}
	// A previous disconnect may have revoked the grant but failed to
	// remove its configuration. Keep the cached choices available for repair.
	var refs []string
	config.doc.Get(devEcoEnterpriseBlock + ".models").ForEach(func(id, _ gjson.Result) bool {
		refs = append(refs, id.String())
		return true
	})
	return refs
}

// ConnectDevEcoEnterprise installs a provider beside the existing providers
// and lets DevEco's own model menu select it. Ordinary sync only writes the
// magpie provider and does not take ownership of this block.
func (a *Agent) ConnectDevEcoEnterprise(refs []string) (c Connection, err error) {
	base := gateway.URL()
	if a.ID != "deveco" || !workBuddyEnterpriseBase(base) {
		return Connection{}, errDevEcoEnterpriseLocal
	}
	unlock, err := lockDevEcoEnterprise()
	if err != nil {
		return Connection{}, err
	}
	defer func() { a.rewired(err) }()
	defer unlock()
	if err := a.checkMagpieOwnership(); err != nil {
		return Connection{}, err
	}
	entries := workBuddyEnterpriseEntries(a.ID)
	if len(refs) == 0 || slices.ContainsFunc(refs, func(ref string) bool {
		return !slices.ContainsFunc(entries, func(e provider.Entry) bool { return e.ID == ref })
	}) {
		return Connection{}, errDevEcoEnterpriseSelection
	}
	entries = slices.DeleteFunc(entries, func(e provider.Entry) bool { return !slices.Contains(refs, e.ID) })
	models := openCodeModelRows(modelsFromEntries(a.ID, entries), "")
	config, err := readDevEcoEnterpriseConfig(a.Path)
	if err != nil {
		return Connection{}, err
	}
	key, err := access.AgentKey(a.ID)
	if err != nil {
		return Connection{}, err
	}
	if config.doc.Get("providers."+devEcoEnterpriseProvider).Exists() ||
		config.doc.Get(devEcoEnterpriseBlock).Exists() && !config.ownsKey(key) {
		return Connection{}, errDevEcoEnterpriseConflict
	}
	err = access.EnsureAgentKey(a.ID, refs, func(secret string) error {
		block := map[string]any{
			"npm": openCodePackages[""], "name": devEcoEnterpriseName,
			"options": map[string]any{"baseURL": base + devEcoEnterpriseRoute, "apiKey": secret},
			"models":  models,
		}
		data, err := edit.PatchJSON(config.raw, []edit.KV{{Path: devEcoEnterpriseBlock, Value: block}}, config.removedModelFields(refs))
		if err != nil {
			return err
		}
		if gateway.URL() != base {
			return errDevEcoEnterpriseChanged
		}
		return config.write(data)
	})
	if err != nil {
		return Connection{}, err
	}
	return Connection{How: "enterprise", Field: "provider", Value: devEcoEnterpriseProvider}, nil
}

// DisconnectDevEcoEnterprise revokes the grant even if its config has been
// moved or edited. It removes only this provider and fields still using it.
func (a *Agent) DisconnectDevEcoEnterprise() (err error) {
	if a.ID != "deveco" {
		return errDevEcoEnterpriseLocal
	}
	unlock, err := lockDevEcoEnterprise()
	if err != nil {
		return err
	}
	defer func() { a.rewired(err) }()
	defer unlock()
	key, err := access.AgentKey(a.ID)
	if err != nil {
		return err
	}
	if err := access.DeleteAgentKey(a.ID); err != nil {
		return err
	}
	config, err := readDevEcoEnterpriseConfig(a.Path)
	if err != nil || !config.ownsKey(key) {
		return err
	}
	data, err := edit.PatchJSON(config.raw, nil, append(config.removedModelFields(nil), devEcoEnterpriseBlock))
	if err != nil {
		return err
	}
	return config.write(data)
}

func lockDevEcoEnterprise() (func(), error) {
	unlock, held := filelock.Lock(filepath.Join(settings.Dir(), "deveco-enterprise.lock"), filelock.Wait)
	if !held {
		return nil, errors.New("Cannot lock DevEco Code's enterprise configuration")
	}
	return unlock, nil
}

type devEcoEnterpriseConfig struct {
	path string
	info os.FileInfo
	raw  []byte
	doc  gjson.Result
}

func readDevEcoEnterpriseConfig(path string) (devEcoEnterpriseConfig, error) {
	config := devEcoEnterpriseConfig{path: path}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return config, nil
	}
	if err != nil {
		return config, err
	}
	if !info.Mode().IsRegular() || edit.IsHardLink(path) {
		return config, errDevEcoEnterpriseConfig
	}
	config.info = info
	config.raw, err = os.ReadFile(path)
	if err != nil || len(bytes.TrimSpace(edit.TrimBOM(config.raw))) == 0 {
		return config, err
	}
	plain := jsonc.ToJSON(edit.TrimBOM(config.raw))
	config.doc = gjson.ParseBytes(plain)
	if providers := config.doc.Get("provider"); !json.Valid(plain) || !config.doc.IsObject() || providers.Exists() && !providers.IsObject() {
		return config, errDevEcoEnterpriseConfig
	}
	return config, nil
}

func (config devEcoEnterpriseConfig) ownsProvider() bool {
	block := config.doc.Get(devEcoEnterpriseBlock)
	if block.Get("name").String() != devEcoEnterpriseName || block.Get("npm").String() != openCodePackages[""] ||
		!access.AgentKeySecret(block.Get("options.apiKey").String()) {
		return false
	}
	u, err := url.Parse(block.Get("options.baseURL").String())
	return err == nil && u.EscapedPath() == devEcoEnterpriseRoute && workBuddyEnterpriseBase(u.Scheme+"://"+u.Host) &&
		u.User == nil && u.RawQuery == "" && !u.ForceQuery && u.Fragment == ""
}

func (config devEcoEnterpriseConfig) ownsKey(key access.Key) bool {
	return config.ownsProvider() && (key.ID == "" || key.Secret == config.doc.Get(devEcoEnterpriseBlock+".options.apiKey").String())
}

func (config devEcoEnterpriseConfig) removedModelFields(refs []string) []string {
	var del []string
	for _, field := range []string{"model", "small_model"} {
		if ref, own := strings.CutPrefix(config.doc.Get(field).String(), devEcoEnterpriseProvider+"/"); own && !slices.Contains(refs, ref) {
			del = append(del, field)
		}
	}
	return del
}

func (config devEcoEnterpriseConfig) write(data []byte) error {
	info, err := os.Lstat(config.path)
	if config.info != nil {
		if err != nil || !os.SameFile(info, config.info) || edit.IsHardLink(config.path) {
			return errDevEcoEnterpriseChanged
		}
		now, err := os.ReadFile(config.path)
		if err != nil || !bytes.Equal(now, config.raw) {
			return errDevEcoEnterpriseChanged
		}
		if info.Mode().Perm()&0o077 == 0 && bytes.Equal(now, data) {
			return nil
		}
	} else if !os.IsNotExist(err) {
		return errDevEcoEnterpriseChanged
	}
	if err := os.MkdirAll(filepath.Dir(config.path), 0o700); err != nil {
		return err
	}
	if err := steady.WriteFile(config.path, data, 0o600); err != nil {
		return err
	}
	filememo.Forget()
	return nil
}
