package agent

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/edit"
	"github.com/yetone/magpie/internal/provider"
)

type codexEnterpriseCatalogReply struct{}

func (codexEnterpriseCatalogReply) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Request: r, Body: io.NopCloser(strings.NewReader(
		`{"data":[{"id":"m1","supported_endpoint_types":["openai-response"]},{"id":"m2","supported_endpoint_types":["openai"]}]}`))}, nil
}

func codexEnterpriseTestModels(t *testing.T) [2]string {
	t.Helper()
	p, err := provider.FromPreset(provider.AICodexGatewayKeyID)
	if err != nil {
		t.Fatal(err)
	}
	p.Key = "fixture-enterprise-upstream-key"
	p.Chat = p.Responses
	if err := provider.Save(p); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(provider.AICodexGatewayHTTPClientForTest(&http.Client{Transport: codexEnterpriseCatalogReply{}}))
	if _, err := p.Fetch(t.Context()); err != nil {
		t.Fatal(err)
	}
	return [2]string{p.ID + "/m1", p.ID + "/m2"}
}

func TestCodexManagedEnterpriseProfileKeepsChatGPT(t *testing.T) {
	const auth = `{"tokens":{"access_token":"x","id_token":"x.e30.x"}}`
	const config = "model = \"gpt-5.5\"\n\n[projects.\"/x\"]\ntrust_level = \"trusted\"\n"
	home, readConfig := codexHome(t, auth, config)
	refs := codexEnterpriseTestModels(t)
	cx := codex(home)
	options := cx.CodexEnterpriseModels()
	for _, ref := range refs {
		if !slices.ContainsFunc(options, func(opt Option) bool { return opt.Ref == ref }) {
			t.Fatalf("Codex did not offer enterprise model %q", ref)
		}
	}
	if got, err := cx.ConnectCodexEnterprise([]string{refs[1]}); err != nil || got.Value != refs[1] {
		t.Fatalf("connect: %+v, %v", got, err)
	}
	first, err := access.AgentKey("codex")
	if err != nil || first.ID == "" {
		t.Fatalf("enrollment missing: %v", err)
	}
	profilePath := filepath.Join(home, ".codex", "pigeon-enterprise.config.toml")
	if err := edit.SetTOMLTop(profilePath, edit.KV{Path: "model_reasoning_effort", Value: "low"}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(profilePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(profilePath, append([]byte("\xef\xbb\xbf"), raw...), 0o600); err != nil {
		t.Fatal(err)
	}
	if got, err := cx.ConnectCodexEnterprise(refs[:]); err != nil || got.Value != refs[1] {
		t.Fatalf("add second model without moving the default: %+v, %v", got, err)
	}
	if _, _, err := access.CheckAgentKey(first.Secret); err == nil {
		t.Fatal("the previous credential still authorizes requests")
	}

	profile, err := readCodexEnterpriseProfile(profilePath)
	if err != nil {
		t.Fatal(err)
	}
	configured := profile.Providers["pigeon-enterprise"]
	if profile.Model != refs[1] || profile.Effort != "low" || configured.WireAPI != "responses" || configured.OpenAIAuth ||
		!strings.HasSuffix(configured.BaseURL, "/agent/codex/v1") {
		t.Fatal("enterprise profile is not configured for Pigeon's local Responses route")
	}
	if runtime.GOOS != "windows" {
		if st, err := os.Stat(profilePath); err != nil || st.Mode().Perm() != 0o600 {
			t.Fatal("the enterprise profile does not have private permissions")
		}
	}
	owner, identity, err := access.CheckAgentKey(configured.LocalKey)
	if err != nil || owner != "codex" || !slices.Equal(identity.Models, refs[:]) {
		t.Fatalf("Codex's gateway key did not get the selected scopes: owner %q, %v", owner, err)
	}
	catalog, err := os.ReadFile(profile.Catalog)
	if err != nil {
		t.Fatal(err)
	}
	var models struct {
		Models []struct{ Slug string }
	}
	if err := json.Unmarshal(catalog, &models); err != nil || len(models.Models) != 2 {
		t.Fatal("Codex profile did not get a catalog of its two authorized models")
	}
	for _, ref := range refs {
		if !slices.ContainsFunc(models.Models, func(m struct{ Slug string }) bool { return m.Slug == ref }) {
			t.Fatalf("enterprise catalog missing %q", ref)
		}
	}
	if err := provider.SetOff(provider.AICodexGatewayKeyID, true); err != nil {
		t.Fatal(err)
	}
	if got := cx.CodexEnterpriseSelection(); !slices.Equal(got, refs[:]) {
		t.Fatalf("disabled provider lost saved selections: %v", got)
	}
	if _, err := cx.ConnectCodexEnterprise([]string{refs[0]}); err == nil {
		t.Fatal("provisioned a disabled enterprise route")
	}
	if err := cx.DisconnectCodexEnterprise(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := access.CheckAgentKey(configured.LocalKey); err == nil {
		t.Fatal("disconnected profile key still authorizes")
	}
	for _, path := range []string{profilePath, profile.Catalog} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Fatalf("managed profile file still exists: %s", filepath.Base(path))
		}
	}
	currentAuth, err := os.ReadFile(filepath.Join(home, ".codex", "auth.json"))
	if err != nil || string(currentAuth) != auth || readConfig() != config {
		t.Fatal("enterprise profile changed the ordinary Codex model or sign-in")
	}
}

func TestCodexManagedEnterpriseProfilePreservesUserProfile(t *testing.T) {
	home, _ := codexHome(t, "", "")
	refs := codexEnterpriseTestModels(t)
	cx := codex(home)
	path := filepath.Join(home, ".codex", "pigeon-enterprise.config.toml")
	custom := []byte("model = \"gpt-5.5\"\n")
	if err := os.WriteFile(path, custom, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := cx.ConnectCodexEnterprise(refs[:]); err != errCodexEnterpriseProfile {
		t.Fatalf("custom profile was not protected: %v", err)
	}
	if err := cx.DisconnectCodexEnterprise(); err != errCodexEnterpriseProfile {
		t.Fatalf("disconnect did not report the custom profile: %v", err)
	}
	if before, err := os.ReadFile(path); err != nil || string(before) != string(custom) {
		t.Fatal("custom profile was overwritten or removed")
	}
	if got := cx.CodexEnterpriseSelection(); len(got) != 0 {
		t.Fatal("failed profile install kept an enterprise grant")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	baseConfig := `[model_providers.pigeon-enterprise]
name = "Custom"
env_key = "CUSTOM_SECRET"
`
	if err := os.WriteFile(cx.Path, []byte(baseConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := cx.ConnectCodexEnterprise(refs[:]); err != errCodexEnterpriseProfile {
		t.Fatalf("overlapping base provider was not rejected: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("created an enterprise profile that could inherit custom credentials")
	}
}
