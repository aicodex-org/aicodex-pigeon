package agent

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"

	"github.com/pelletier/go-toml/v2"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/codexcat"
	"github.com/yetone/magpie/internal/edit"
	"github.com/yetone/magpie/internal/filelock"
	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
	"github.com/yetone/magpie/internal/steady"
)

const (
	codexEnterpriseProfile = "pigeon-enterprise"
	codexEnterpriseMarker  = "# Managed by Pigeon for enterprise models.\n"

	// CodexEnterpriseLaunch starts a session with the enterprise profile.
	CodexEnterpriseLaunch = "codex -p " + codexEnterpriseProfile
)

var (
	errCodexEnterpriseLocal     = &UnavailableModelsError{Said: "Codex enterprise models require a gateway on this computer's loopback address."}
	errCodexEnterpriseSelection = &UnavailableModelsError{Said: "Choose at least one available enterprise model for Codex."}
	errCodexEnterpriseProfile   = &UnavailableModelsError{Said: "Codex already has a pigeon-enterprise profile that Pigeon does not manage."}
	errCodexEnterpriseConfig    = &UnavailableModelsError{Said: "Pigeon could not read the Codex configuration. Check config.toml and try again."}
)

type codexEnterpriseProvider struct {
	Name       string `toml:"name"`
	BaseURL    string `toml:"base_url"`
	WireAPI    string `toml:"wire_api"`
	LocalKey   string `toml:"experimental_bearer_token"`
	OpenAIAuth bool   `toml:"requires_openai_auth"`
}

type codexEnterpriseConfig struct {
	Model     string                             `toml:"model"`
	Provider  string                             `toml:"model_provider"`
	Catalog   string                             `toml:"model_catalog_json"`
	Effort    string                             `toml:"model_reasoning_effort,omitempty"`
	Tier      string                             `toml:"service_tier,omitempty"`
	Providers map[string]codexEnterpriseProvider `toml:"model_providers"`
}

func (a *Agent) localCodexEnterprise() bool {
	return a.ID == "codex" && a.WSL == "" && filepath.IsAbs(a.Dir)
}

func (a *Agent) codexEnterprisePath() string {
	return filepath.Join(a.Dir, codexEnterpriseProfile+".config.toml")
}

func codexEnterpriseCatalogPath() string {
	return filepath.Join(settings.Dir(), "codex-enterprise-models.json")
}

// CodexEnterpriseModels lists the models the separate enterprise profile can
// ask for on the local Responses endpoint.
func (a *Agent) CodexEnterpriseModels() []Option {
	if !a.localCodexEnterprise() || !workBuddyEnterpriseBase(gateway.URL()) {
		return nil
	}
	var options []Option
	for _, e := range workBuddyEnterpriseEntries("codex") {
		options = append(options, Option{Value: e.ID, Ref: e.ID, Label: e.PlainName(), Icon: e.Provider.Icon})
	}
	return options
}

// CodexEnterpriseSelection describes the saved grant even when the enterprise
// provider is off or its catalog temporarily unavailable.
func (a *Agent) CodexEnterpriseSelection() []string {
	if !a.localCodexEnterprise() {
		return nil
	}
	key, err := access.AgentKey(a.ID)
	if err != nil {
		return nil
	}
	if key.ID != "" {
		return slices.Clone(key.Models)
	}
	// A failed profile removal after revocation remains available to retry.
	if profile, err := readCodexEnterpriseProfile(a.codexEnterprisePath()); err == nil && profile.Model != "" {
		return []string{profile.Model}
	}
	return nil
}

// ConnectCodexEnterprise publishes a distinct -p pigeon-enterprise profile.
// Codex's config.toml and auth.json continue to belong to its usual session.
func (a *Agent) ConnectCodexEnterprise(refs []string) (Connection, error) {
	base := gateway.URL()
	if !a.localCodexEnterprise() || !workBuddyEnterpriseBase(base) {
		return Connection{}, errCodexEnterpriseLocal
	}
	if len(refs) == 0 {
		return Connection{}, errCodexEnterpriseSelection
	}
	entries := workBuddyEnterpriseEntries("codex")
	selected := make([]provider.Entry, 0, len(refs))
	for choice, ref := range refs {
		if slices.Contains(refs[:choice], ref) {
			continue
		}
		i := slices.IndexFunc(entries, func(e provider.Entry) bool { return e.ID == ref })
		if i < 0 {
			return Connection{}, errCodexEnterpriseSelection
		}
		selected = append(selected, entries[i])
	}
	catalogPath := codexEnterpriseCatalogPath()
	unlock, held := filelock.Lock(catalogPath+".lock", filelock.Wait)
	if !held {
		return Connection{}, errors.New("Cannot lock the Codex enterprise profile")
	}
	defer unlock()
	if err := a.checkCodexEnterpriseProfileName(); err != nil {
		return Connection{}, err
	}

	path := a.codexEnterprisePath()
	current, err := readCodexEnterpriseProfile(path)
	if err != nil {
		return Connection{}, err
	}
	model, effort, tier := refs[0], "", ""
	if slices.Contains(refs, current.Model) {
		model, effort, tier = current.Model, current.Effort, current.Tier
	}
	catalog := codexcat.CatalogAt(modelsFromEntries("codex", selected), effort)
	err = access.EnsureAgentKey(a.ID, refs, func(secret string) error {
		if gateway.URL() != base {
			return errCodexEnterpriseLocal
		}
		if err := os.MkdirAll(a.Dir, 0o700); err != nil {
			return err
		}
		conf := codexEnterpriseConfig{
			Model:    model,
			Provider: codexEnterpriseProfile,
			Catalog:  catalogPath,
			Effort:   effort,
			Tier:     tier,
			Providers: map[string]codexEnterpriseProvider{codexEnterpriseProfile: {
				Name:     "Pigeon Enterprise",
				BaseURL:  base + "/agent/codex/v1",
				WireAPI:  "responses",
				LocalKey: secret,
			}},
		}
		data, err := toml.Marshal(conf)
		if err != nil {
			return err
		}
		return edit.Atomically(func() error {
			if err := steady.WriteFile(catalogPath, catalog, 0o600); err != nil {
				return err
			}
			return steady.WriteFile(path, append([]byte(codexEnterpriseMarker), data...), 0o600)
		}, catalogPath)
	})
	if err != nil {
		return Connection{}, err
	}
	return Connection{How: "enterprise", Field: "model", Value: model}, nil
}

// DisconnectCodexEnterprise revokes the grant before taking away the profile.
// It is separate from the ordinary Codex connection switch.
func (a *Agent) DisconnectCodexEnterprise() error {
	if !a.localCodexEnterprise() {
		return errCodexEnterpriseLocal
	}
	catalogPath := codexEnterpriseCatalogPath()
	unlock, held := filelock.Lock(catalogPath+".lock", filelock.Wait)
	if !held {
		return errors.New("Cannot lock the Codex enterprise profile")
	}
	defer unlock()
	path := a.codexEnterprisePath()
	profile, err := readCodexEnterpriseProfile(path)
	if revokeErr := access.DeleteAgentKey(a.ID); revokeErr != nil {
		return revokeErr
	}
	if err != nil {
		return err
	}
	if profile.Provider != "" {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	if err := os.Remove(catalogPath); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func readCodexEnterpriseProfile(path string) (codexEnterpriseConfig, error) {
	var profile codexEnterpriseConfig
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return profile, nil
	}
	if err != nil {
		return profile, err
	}
	if !info.Mode().IsRegular() || edit.IsHardLink(path) {
		return profile, errCodexEnterpriseProfile
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return profile, err
	}
	if !bytes.HasPrefix(edit.TrimBOM(raw), []byte(codexEnterpriseMarker)) ||
		edit.UnmarshalTOMLStrict(raw, &profile) != nil ||
		profile.Provider != codexEnterpriseProfile || len(profile.Providers) != 1 || profile.Providers[codexEnterpriseProfile].WireAPI != "responses" {
		return codexEnterpriseConfig{}, errCodexEnterpriseProfile
	}
	return profile, nil
}

func (a *Agent) checkCodexEnterpriseProfileName() error {
	raw, err := os.ReadFile(filepath.Join(a.Dir, "config.toml"))
	if os.IsNotExist(err) {
		return nil
	}
	var config struct {
		Profile   string         `toml:"profile"`
		Profiles  map[string]any `toml:"profiles"`
		Providers map[string]any `toml:"model_providers"`
	}
	if err != nil || edit.UnmarshalTOML(edit.TOMLWithout(raw, "projects"), &config) != nil {
		return errCodexEnterpriseConfig
	}
	_, hasProvider := config.Providers[codexEnterpriseProfile]
	_, hasProfile := config.Profiles[codexEnterpriseProfile]
	// Codex merges named provider tables across layers. A custom entry under
	// this name could otherwise contribute its own auth or endpoint fields.
	if hasProvider || hasProfile || config.Profile == codexEnterpriseProfile {
		return errCodexEnterpriseProfile
	}
	return nil
}
