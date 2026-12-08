package agent

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/edit"
	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/steady"
)

func devEcoEnterpriseFixture(t *testing.T) (*Agent, string, string) {
	t.Helper()
	home := syncHome(t)
	t.Setenv("PIGEON_ADDR", "127.0.0.1:39545")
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
	return deveco(home, filepath.Join(home, ".config")), p.ID + "/gpt-6.1-sol", p.ID + "/gpt-6.2-sol"
}

func TestDevEcoEnterpriseConnectPreservesOrdinaryConfig(t *testing.T) {
	a, chat, responses := devEcoEnterpriseFixture(t)
	writeFile(t, a.Path, `{
  // My DevEco setup.
  "model": "deveco/glm-5",
  "small_model": "mine/x",
  "provider": {"mine":{"name":"My endpoint","options":{"apiKey":"own-key"}}},
}`)
	get := func(k string) string { v, _ := edit.GetJSON(a.Path, k); return v }
	if opts := a.DevEcoEnterpriseModels(); len(opts) != 2 ||
		!slices.ContainsFunc(opts, func(o Option) bool { return o.Ref == responses }) {
		t.Fatalf("enterprise choices = %+v", opts)
	}
	if _, err := a.ConnectDevEcoEnterprise([]string{responses, "relay/glm-4.6"}); err == nil {
		t.Fatal("ordinary model received a scoped enterprise grant")
	}
	if _, err := a.ConnectDevEcoEnterprise([]string{chat, responses}); err != nil {
		t.Fatal(err)
	}
	key, err := access.AgentKey(a.ID)
	if err != nil || key.ID == "" || !slices.Equal(key.Models, []string{chat, responses}) ||
		!slices.Equal(a.DevEcoEnterpriseSelection(), key.Models) {
		t.Fatalf("DevEco enterprise enrollment did not keep the chosen scope: %v", err)
	}
	if model := get("model"); model != "deveco/glm-5" || get("small_model") != "mine/x" ||
		get("provider.mine.options.apiKey") != "own-key" || !strings.Contains(readFile(a.Path), "// My DevEco setup.") {
		t.Fatal("adding an enterprise provider changed the user's configuration")
	}
	if get(devEcoEnterpriseBlock+".npm") != "@ai-sdk/openai-compatible" ||
		get(devEcoEnterpriseBlock+".options.baseURL") != gateway.URL()+"/agent/deveco/v1" ||
		get(devEcoEnterpriseBlock+".options.apiKey") != key.Secret || strings.Contains(readFile(a.Path), "fixture-upstream-secret") {
		t.Fatal("DevEco config does not contain the scoped Pigeon Chat Completions provider")
	}
	if st, err := os.Stat(a.Path); err != nil || runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Fatal("configuration containing the local key is not private")
	}
	if err := a.Connect(); err != nil {
		t.Fatal(err)
	}
	if err := a.Sync(); err != nil {
		t.Fatal(err)
	}
	if get(devEcoEnterpriseBlock+".options.apiKey") != key.Secret || get("provider.magpie.options.apiKey") != gateway.TokenFor(a.ID) {
		t.Fatal("ordinary connect or sync replaced the scoped enterprise configuration")
	}
	if _, err := a.ConnectDevEcoEnterprise([]string{responses}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := access.CheckAgentKey(key.Secret); err == nil {
		t.Fatal("previous DevEco credential survived a model scope change")
	}
	current, err := access.AgentKey(a.ID)
	if err != nil || !slices.Equal(current.Models, []string{responses}) || get(devEcoEnterpriseBlock+".options.apiKey") != current.Secret {
		t.Fatal("model scope update did not rotate and publish the matching key")
	}
	if err := a.DisconnectDevEcoEnterprise(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := access.CheckAgentKey(current.Secret); err == nil {
		t.Fatal("disconnected DevEco key still authorizes requests")
	}
	if _, exists := edit.GetJSON(a.Path, devEcoEnterpriseBlock); exists ||
		get("provider.magpie.options.apiKey") != gateway.TokenFor(a.ID) || get("small_model") != "mine/x" ||
		get("provider.mine.options.apiKey") != "own-key" || len(a.DevEcoEnterpriseSelection()) != 0 {
		t.Fatal("disconnect did not remove only the enterprise authorization and provider")
	}
}

func TestDevEcoEnterpriseConnectionRejectsUserOwnedProvider(t *testing.T) {
	a, ref, _ := devEcoEnterpriseFixture(t)
	const original = `{"provider":{"pigeon-enterprise":{"name":"Custom provider","options":{"baseURL":"https://example.invalid"}}}}`
	writeFile(t, a.Path, original)
	if _, err := a.ConnectDevEcoEnterprise([]string{ref}); err == nil {
		t.Fatal("overwrote a custom provider with a matching name")
	}
	if k, err := access.AgentKey(a.ID); err != nil || k.ID != "" || readFile(a.Path) != original {
		t.Fatalf("refused enterprise connection left an authorization or changed the config: %v", err)
	}
}

func TestDevEcoEnterpriseRetainsGrantIfConfigWriteFails(t *testing.T) {
	a, first, second := devEcoEnterpriseFixture(t)
	if _, err := a.ConnectDevEcoEnterprise([]string{first}); err != nil {
		t.Fatal(err)
	}
	before, err := access.AgentKey(a.ID)
	if err != nil {
		t.Fatal(err)
	}
	config := readFile(a.Path)
	previousSync := steady.Sync
	defer func() { steady.Sync = previousSync }()
	writeFailure := errors.New("test DevEco config flush failed")
	steady.Sync = func(f *os.File) error {
		if strings.HasPrefix(filepath.Base(f.Name()), "."+filepath.Base(a.Path)+".") {
			return writeFailure
		}
		return previousSync(f)
	}
	if _, err := a.ConnectDevEcoEnterprise([]string{second}); !errors.Is(err, writeFailure) {
		t.Fatalf("next enterprise scope did not report the config failure: %v", err)
	}
	current, err := access.AgentKey(a.ID)
	if err != nil || current.Secret != before.Secret || !slices.Equal(current.Models, []string{first}) || readFile(a.Path) != config {
		t.Fatalf("failed config write changed the working enterprise authorization: %v", err)
	}
}
