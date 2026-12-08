package agent

import (
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/edit"
	"github.com/yetone/magpie/internal/provider"
)

type aicodexCatalogReply struct{}

func (aicodexCatalogReply) RoundTrip(r *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Request: r, Body: io.NopCloser(strings.NewReader(
		`{"data":[{"id":"m1","supported_endpoint_types":["openai-response"]}]}`))}, nil
}

func TestEnterpriseModelIsNotOfferedForAutomaticWiring(t *testing.T) {
	home, _ := codexHome(t, "", "")
	t.Setenv("OPENCLAW_HOME", "")
	if err := provider.SetOff("fake", true); err != nil {
		t.Fatal(err)
	}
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
	ref := p.ID + "/m1"
	if !slices.ContainsFunc(provider.Served(), func(e provider.Entry) bool { return e.ID == ref }) {
		t.Fatal("enterprise model missing from the gateway catalog")
	}
	for _, a := range []*Agent{openClaw(home), vscodeAt(home), grok(home)} {
		if opts := a.Field("model").Options(a.Values()); slices.ContainsFunc(opts, func(o Option) bool { return o.Ref == ref }) {
			t.Fatalf("%s offered an enterprise route on its automatic key", a.Name)
		}
		var unavailable *UnavailableModelsError
		if _, err := a.Spell("model", ref); !errors.As(err, &unavailable) {
			t.Fatalf("%s accepted a typed enterprise model on its default key: %v", a.Name, err)
		}
		if err := a.Connect(); !errors.As(err, &unavailable) || !strings.Contains(err.Error(), "named local gateway key") || a.Wired() {
			t.Fatalf("%s connect = %v, wired = %v", a.Name, err, a.Wired())
		}
	}
}

func TestCodexEnterpriseKeyAndChoiceSurviveDisable(t *testing.T) {
	home, _ := codexHome(t, "", "")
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
	ref := p.ID + "/m1"
	cx := codex(home)
	if err := cx.Field("scope").Set("profile"); err != nil {
		t.Fatal(err)
	}
	cx = codex(home)
	if err := cx.Apply("model", ref); err != nil {
		t.Fatal(err)
	}
	key, err := access.Update("add-key", access.Change{Name: "enterprise model"})
	if err != nil {
		t.Fatal(err)
	}
	caller, err := access.Check(key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := access.Update("models-key", access.Change{Key: caller.KeyID, Models: []string{ref}}); err != nil {
		t.Fatal(err)
	}
	if err := edit.SetTOMLKey(cx.Path, "model_providers.magpie", "experimental_bearer_token", key); err != nil {
		t.Fatal(err)
	}
	if err := cx.Sync(); err != nil {
		t.Fatal(err)
	}
	if value, err := cx.Spell("model", ref); err != nil || value != ref {
		t.Fatalf("scoped profile enterprise choice = %q, %v", value, err)
	}
	if profile, err := edit.GetTOMLTable(cx.Path, "model_providers.magpie"); err != nil || profile["experimental_bearer_token"] != key {
		t.Fatalf("profile sync did not preserve the scoped caller key")
	}
	if got := cx.sharedModels()["model"]; got != "" {
		t.Fatalf("shared agent settings exposed the local enterprise model: %q", got)
	}
	seen := false
	for _, choice := range picks() {
		seen = seen || choice.a.ID == "codex" && choice.ref == ref
	}
	if !seen {
		t.Fatal("the profile was not detected as a candidate for reseating")
	}
	if moves, err := Reseat(func() error { return provider.SetOff(p.ID, true) }); err != nil || len(moves) != 0 {
		t.Fatalf("enterprise profile was moved to a different supplier: %+v, %v", moves, err)
	}
	if got, ok := edit.GetTOMLTop(cx.Path, "model"); !ok || got != ref {
		t.Fatalf("model after disable = %q, found=%v, want %q", got, ok, ref)
	}
}
