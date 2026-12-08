package agent

import (
	"bytes"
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
	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/provider"
)

type workBuddyEnterpriseReply struct{}

func (workBuddyEnterpriseReply) RoundTrip(r *http.Request) (*http.Response, error) {
	const models = `{"data":[{"id":"gpt-6.1-sol","supported_endpoint_types":["openai"]},{"id":"gpt-6.2-sol","supported_endpoint_types":["openai-response"]},{"id":"claude-only","supported_endpoint_types":["anthropic"]}]}`
	return &http.Response{StatusCode: http.StatusOK, Request: r, Body: io.NopCloser(strings.NewReader(models))}, nil
}

func workBuddyEnterpriseFixture(t *testing.T) (*Agent, provider.Provider) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, ".cache"))
	t.Setenv("PIGEON_ADDR", "127.0.0.1:39545")
	t.Setenv("WORKBUDDY_CONFIG_DIR", "")
	p, err := provider.FromPreset(provider.AICodexGatewayKeyID)
	if err != nil {
		t.Fatal(err)
	}
	p.Key, p.Chat = "fixture-upstream-secret", p.Responses
	if err := provider.Save(p); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(provider.AICodexGatewayHTTPClientForTest(&http.Client{Transport: workBuddyEnterpriseReply{}}))
	if _, err := p.Fetch(t.Context()); err != nil {
		t.Fatal(err)
	}
	return workbuddyAI(home), p
}

func writeWorkBuddyFixture(t *testing.T, path string, data []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestWorkBuddyEnterpriseConnectKeepsExactGrants(t *testing.T) {
	a, p := workBuddyEnterpriseFixture(t)
	ref := p.ID + "/gpt-6.2-sol"
	original := []byte(`{"models":[{"id":"mine","vendor":"custom","url":"https://own.example/v1/chat/completions","temperature":0.7}],"availableModels":["mine"],"extra":7}`)
	writeWorkBuddyFixture(t, a.Path, original)
	if err := provider.Save(provider.Provider{ID: "ordinary", Key: "fixture", Chat: "https://example.invalid/v1", Models: []string{"m1"}}); err != nil {
		t.Fatal(err)
	}
	options := a.WorkBuddyEnterpriseModels()
	if len(options) != 2 || !slices.ContainsFunc(options, func(o Option) bool { return o.Ref == ref && o.Value == ref }) {
		t.Fatalf("enterprise choices: %+v", options)
	}
	for _, bad := range [][]string{nil, {p.ID + "/*"}, {ref, "ordinary/m1"}} {
		if _, err := a.ConnectWorkBuddyEnterprise(bad, false); err == nil {
			t.Fatalf("accepted unavailable grants %v", bad)
		}
	}
	if k, err := access.AgentKey(a.ID); err != nil || k.ID != "" {
		t.Fatal("invalid selection minted a key")
	}
	if _, err := a.ConnectWorkBuddyEnterprise([]string{ref}, false); err != nil {
		t.Fatal(err)
	}
	key, err := access.AgentKey(a.ID)
	if err != nil || key.Secret == "" || !slices.Equal(key.Models, []string{ref}) {
		t.Fatal("WorkBuddy did not receive the requested scoped key")
	}
	if !a.Wired() || a.ManagedByMagpie() || !slices.Equal(a.WorkBuddyEnterpriseSelection(), []string{ref}) {
		t.Fatal("WorkBuddy enterprise connection state was not recorded")
	}
	check := func(disabled bool) workbuddyDoc {
		t.Helper()
		d, err := workbuddyRead(a.Path)
		if err != nil || len(d.models) != 2 || string(d.rest["extra"]) != "7" {
			t.Fatal("WorkBuddy config lost its native structure or unrelated models")
		}
		native, _ := workbuddyMine(d.models[0])
		var rawOptions []string
		if err := json.Unmarshal(d.rest["availableModels"], &rawOptions); err != nil || !slices.Equal(rawOptions, []string{"mine", ref}) {
			t.Fatalf("WorkBuddy model menu = %v", rawOptions)
		}
		e, _ := workbuddyMine(d.models[1])
		if native.ID != "mine" || !bytes.Contains(d.models[0], []byte(`"temperature": 0.7`)) || e.ID != ref || e.Vendor != "pigeon" ||
			e.APIKey != key.Secret || e.APIKey == p.Key || e.URL != gateway.URL()+buddyPigeonPath(a.ID) || (e.Disabled != nil && *e.Disabled) != disabled {
			t.Fatal("WorkBuddy did not preserve the native entry and scoped enterprise route")
		}
		return d
	}
	d := check(false)
	if st, err := os.Stat(a.Path); err != nil || runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Fatal("enterprise configuration must be private")
	}
	// WorkBuddy's editor can change the vendor marker while keeping the
	// caller key. The managed row and local disabled preference still sync.
	var changed map[string]any
	if err := json.Unmarshal(d.models[1], &changed); err != nil {
		t.Fatal(err)
	}
	changed["vendor"], changed["disabled"] = "Custom", true
	d.models[1], _ = json.Marshal(changed)
	d.rest["models"], _ = json.Marshal(d.models)
	b, _ := json.Marshal(d.rest)
	writeWorkBuddyFixture(t, a.Path, b)
	if err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	check(true)
	if err := provider.SetOff(p.ID, true); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PIGEON_ADDR", "127.0.0.1:39546")
	if err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	check(true)
	if err := access.DeleteAgentKey(a.ID); err != nil {
		t.Fatal(err)
	}
	if err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	d, err = workbuddyRead(a.Path)
	if err != nil || len(d.models) != 1 || a.Wired() || len(a.WorkBuddyEnterpriseSelection()) != 0 {
		t.Fatal("revocation left an enterprise row or recreated an ordinary connection")
	}
	if err := provider.SetOff(p.ID, false); err != nil {
		t.Fatal(err)
	}
	if _, err := a.ConnectWorkBuddyEnterprise([]string{ref}, false); err != nil {
		t.Fatal(err)
	}
	if err := a.Disconnect(); err != nil || a.Wired() {
		t.Fatalf("disconnect failed: %v", err)
	}
	if k, err := access.AgentKey(a.ID); err != nil || k.ID != "" {
		t.Fatal("disconnect left a scoped key active")
	}
}

func TestWorkBuddyEnterpriseLeavesConflictingCustomModelsAlone(t *testing.T) {
	a, p := workBuddyEnterpriseFixture(t)
	first, collision := p.ID+"/gpt-6.1-sol", p.ID+"/gpt-6.2-sol"
	original := []byte(`[{"id":"` + collision + `","vendor":"Custom","apiKey":"fixture-own-secret","url":"https://own.example/v1/chat/completions"}]`)
	writeWorkBuddyFixture(t, a.Path, original)
	if _, err := a.ConnectWorkBuddyEnterprise([]string{first}, false); err != nil {
		t.Fatal(err)
	}
	key, err := access.AgentKey(a.ID)
	if err != nil || key.ID == "" {
		t.Fatal("initial grant missing")
	}
	before, err := os.ReadFile(a.Path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.ConnectWorkBuddyEnterprise([]string{first, collision}, false); err != errWorkBuddyModelConflict {
		t.Fatalf("custom model conflict = %v", err)
	}
	if after, err := os.ReadFile(a.Path); err != nil || !bytes.Equal(before, after) {
		t.Fatal("refused enrollment changed WorkBuddy's settings")
	}
	if retained, err := access.AgentKey(a.ID); err != nil || retained.Secret != key.Secret || !slices.Equal(retained.Models, []string{first}) {
		t.Fatal("refused enrollment changed the previous grant")
	}
}

func TestWorkBuddyEnterprisePreviewDoesNotRevokeOrExposeKey(t *testing.T) {
	a, p := workBuddyEnterpriseFixture(t)
	ref := p.ID + "/gpt-6.2-sol"
	if _, err := a.ConnectWorkBuddyEnterprise([]string{ref}, false); err != nil {
		t.Fatal(err)
	}
	key, err := access.AgentKey(a.ID)
	if err != nil || key.ID == "" {
		t.Fatal("initial grant missing")
	}
	d, err := workbuddyRead(a.Path)
	if err != nil {
		t.Fatal(err)
	}
	compact, err := json.Marshal(d.models)
	if err != nil {
		t.Fatal(err)
	}
	writeWorkBuddyFixture(t, a.Path, compact)
	changes := previewOf(t, a)
	if len(changes) == 0 || previewSays(changes, "-", key.Secret) || previewSays(changes, "~", key.Secret) {
		t.Fatal("preview omitted the removal or exposed the scoped key")
	}
	if retained, err := access.AgentKey(a.ID); err != nil || retained.Secret != key.Secret {
		t.Fatal("preview revoked the scoped key in the active settings")
	}
	if err := os.Remove(a.Path); err != nil {
		t.Fatal(err)
	}
	if err := a.Disconnect(); err != nil {
		t.Fatal(err)
	}
	if remaining, err := access.AgentKey(a.ID); err != nil || remaining.ID != "" {
		t.Fatal("disconnect left a scoped key active when the config was missing")
	}
}

func TestWorkBuddyEnterpriseMagpieHandoffRequiresConfirmation(t *testing.T) {
	a, p := workBuddyEnterpriseFixture(t)
	ref := p.ID + "/gpt-6.1-sol"
	original := []byte(`[{"id":"old","vendor":"magpie","apiKey":"magpie-workbuddy-ai","url":"http://127.0.0.1:3425/v1/chat/completions"}]`)
	writeWorkBuddyFixture(t, a.Path, original)
	if a.MagpieHandoff() || !a.WorkBuddyEnterpriseHandoff() {
		t.Fatal("enterprise-only transfer should be offered separately")
	}
	if _, err := a.ConnectWorkBuddyEnterprise([]string{ref}, false); err == nil {
		t.Fatal("transfer succeeded without confirmation")
	}
	if k, err := access.AgentKey(a.ID); err != nil || k.ID != "" {
		t.Fatal("unconfirmed transfer minted a key")
	}
	if _, err := a.ConnectWorkBuddyEnterprise([]string{ref}, true); err != nil {
		t.Fatal(err)
	}
	if backup, err := os.ReadFile(a.Path + beforePigeon); err != nil || !bytes.Equal(backup, original) {
		t.Fatal("transfer did not retain an exact copy of the previous configuration")
	}
	if a.ManagedByMagpie() || !a.Wired() || !slices.Equal(a.WorkBuddyEnterpriseSelection(), []string{ref}) {
		t.Fatal("enterprise handoff did not change owner and connect")
	}
}
