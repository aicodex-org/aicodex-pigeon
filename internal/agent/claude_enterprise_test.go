package agent

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/edit"
	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/steady"
)

func installClaudeEnterpriseFixture(t *testing.T) string {
	t.Helper()
	p, err := provider.FromPreset(provider.AICodexGatewayKeyID)
	if err != nil {
		t.Fatal(err)
	}
	p.Key = "enterprise-test-upstream-key"
	if err := provider.Save(p); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(provider.AICodexGatewayHTTPClientForTest(&http.Client{Transport: aicodexCatalogReply{}}))
	if _, err := p.Fetch(t.Context()); err != nil {
		t.Fatal(err)
	}
	return p.ID + "/m1"
}

func TestClaudeEnterpriseEnrollmentRestoresUserSettings(t *testing.T) {
	home, _ := ccHahaHome(t)
	ref := installClaudeEnterpriseFixture(t)
	a := claude(home)
	if err := edit.SetJSON(a.Path,
		edit.KV{Path: "env.ANTHROPIC_BASE_URL", Value: "https://mine.example/"},
		edit.KV{Path: "env.ANTHROPIC_API_KEY", Value: "user-api-key"},
		edit.KV{Path: "env.ANTHROPIC_AUTH_TOKEN", Value: "user-auth-token"},
		edit.KV{Path: "env.ANTHROPIC_MODEL", Value: "user-model-env"},
		edit.KV{Path: "model", Value: "user-model"},
	); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(a.ClaudeEnterpriseModels(), func(o Option) bool { return o.Ref == ref }) {
		t.Fatal("Responses-only enterprise model missing from the Claude selection")
	}
	if _, err := a.ConnectClaudeEnterprise([]string{ref, ref}); err == nil {
		t.Fatal("multiple Claude model selections were accepted")
	}
	if _, err := a.ConnectClaudeEnterprise([]string{ref}); err != nil {
		t.Fatal(err)
	}
	key, err := access.AgentKey(a.ID)
	if err != nil || !access.AgentKeySecret(key.Secret) || !slices.Equal(key.Models, []string{ref}) {
		t.Fatalf("Agent grant was not stored: %v", err)
	}
	assertSetting := func(path, want string) {
		t.Helper()
		if have, exists := edit.GetJSON(a.Path, path); !exists || have != want {
			t.Fatalf("%s: existence=%t, incorrect value=%t", path, exists, have != want)
		}
	}
	assertSetting("env.ANTHROPIC_BASE_URL", gateway.URL()+"/agent/claude")
	assertSetting("env.ANTHROPIC_AUTH_TOKEN", key.Secret)
	assertSetting("env.ANTHROPIC_API_KEY", "")
	assertSetting("model", ref)
	for _, name := range claudeModelEnv {
		assertSetting("env."+name, ref)
	}
	if !a.Wired() || a.Check() != "" || !slices.Equal(a.ClaudeEnterpriseSelection(), []string{ref}) {
		t.Fatalf("enterprise enrollment not reported: %s", a.Check())
	}
	t.Setenv("PIGEON_ADDR", "127.0.0.1:49681")
	if a.Check() == "" {
		t.Fatal("changing the gateway port did not mark the configuration as drifted")
	}
	if err := a.Reapply(); err != nil {
		t.Fatal(err)
	}
	assertSetting("env.ANTHROPIC_BASE_URL", gateway.URL()+"/agent/claude")
	assertSetting("env.ANTHROPIC_AUTH_TOKEN", key.Secret)
	if launch, err := ClaudeLaunch(home); err != nil || launch != a.Path {
		t.Fatalf("pigeon claude run did not retain the enterprise configuration: %v", err)
	}
	if err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	if err := a.Follow(); err != nil {
		t.Fatal(err)
	}
	if err := a.Field("model").Set("deepseek/pro"); !errors.Is(err, errClaudeEnterpriseActive) {
		t.Fatalf("ordinary model setter wrote over the enterprise route: %v", err)
	}
	if err := edit.SetJSON(a.Path, edit.KV{Path: "env.CUSTOM_SETTING", Value: "added while connected"}); err != nil {
		t.Fatal(err)
	}
	if err := a.Disconnect(); err != nil {
		t.Fatal(err)
	}
	assertSetting("env.ANTHROPIC_BASE_URL", "https://mine.example/")
	assertSetting("env.ANTHROPIC_API_KEY", "user-api-key")
	assertSetting("env.ANTHROPIC_AUTH_TOKEN", "user-auth-token")
	assertSetting("env.ANTHROPIC_MODEL", "user-model-env")
	assertSetting("env.CUSTOM_SETTING", "added while connected")
	assertSetting("model", "user-model")
	if _, _, err := access.CheckAgentKey(key.Secret); err == nil || a.HasClaudeEnterpriseConnection() {
		t.Fatal("disconnect did not revoke the grant and remove the enrollment")
	}
}

func TestCcHahaEnterpriseEnrollmentKeepsOtherProviders(t *testing.T) {
	home, path := ccHahaHome(t)
	ref := installClaudeEnterpriseFixture(t)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(ccHahaOrig), 0o600); err != nil {
		t.Fatal(err)
	}
	a := ccHaha(home)
	if _, err := a.ConnectClaudeEnterprise([]string{ref}); err != nil {
		t.Fatal(err)
	}
	key, err := access.AgentKey(a.ID)
	if err != nil || !access.AgentKeySecret(key.Secret) {
		t.Fatalf("missing cc-haha enrollment: %v", err)
	}
	_, doc, err := claudeEnterpriseDoc(path)
	if err != nil {
		t.Fatal(err)
	}
	id := doc.Get("activeId").String()
	entry := ccHahaEnterpriseEntry(doc, id)
	if !a.Wired() || a.Check() != "" || entry.Get("presetId").String() != "custom" ||
		entry.Get("apiKey").String() != key.Secret || entry.Get("baseUrl").String() != gateway.URL()+"/agent/cc-haha" ||
		entry.Get("models.main").String() != ref || entry.Get("models.haiku").String() != ref {
		t.Fatal("cc-haha did not activate the scoped custom Messages provider")
	}
	settings := filepath.Join(filepath.Dir(path), "settings.json")
	if err := edit.SetJSON(settings,
		edit.KV{Path: "providerEnvOwner", Value: id},
		edit.KV{Path: "env.ANTHROPIC_AUTH_TOKEN", Value: key.Secret},
		edit.KV{Path: "env.MY_SETTING", Value: "keep"},
	); err != nil {
		t.Fatal(err)
	}
	if err := a.Disconnect(); err != nil {
		t.Fatal(err)
	}
	if restored, err := os.ReadFile(path); err != nil || !sameJSON(ccHahaOrig, json.RawMessage(restored)) {
		t.Fatalf("previous providers were not restored: %v", err)
	}
	if _, exists := edit.GetJSON(settings, "env.ANTHROPIC_AUTH_TOKEN"); exists {
		t.Fatal("cc-haha's copied credential stayed in settings")
	}
	if value, _ := edit.GetJSON(settings, "env.MY_SETTING"); value != "keep" {
		t.Fatal("cc-haha's unrelated settings were changed")
	}
	if _, _, err := access.CheckAgentKey(key.Secret); err == nil {
		t.Fatal("cc-haha's key remained enabled")
	}
}

func TestClaudeEnterpriseEnrollmentRollsBackAfterConfigWriteFails(t *testing.T) {
	home, _ := ccHahaHome(t)
	ref := installClaudeEnterpriseFixture(t)
	a := claude(home)
	if err := edit.SetJSON(a.Path, edit.KV{Path: "model", Value: "user-model"}); err != nil {
		t.Fatal(err)
	}
	fail := errors.New("simulated settings write failure")
	sync := steady.Sync
	steady.Sync = func(f *os.File) error {
		if strings.HasPrefix(f.Name(), filepath.Join(filepath.Dir(a.Path), ".settings.json.")) {
			return fail
		}
		return sync(f)
	}
	t.Cleanup(func() { steady.Sync = sync })
	if _, err := a.ConnectClaudeEnterprise([]string{ref}); !errors.Is(err, fail) {
		t.Fatalf("expected config write failure, got %v", err)
	}
	steady.Sync = sync
	key, err := access.AgentKey(a.ID)
	if err != nil || key.ID != "" || a.HasClaudeEnterpriseConnection() {
		t.Fatalf("the failed write left a grant or restore marker: %v", err)
	}
	if value, _ := edit.GetJSON(a.Path, "model"); value != "user-model" {
		t.Fatal("config changed despite the failed write")
	}
	if _, err := a.ConnectClaudeEnterprise([]string{ref}); err != nil {
		t.Fatalf("enrollment could not be retried: %v", err)
	}
}
