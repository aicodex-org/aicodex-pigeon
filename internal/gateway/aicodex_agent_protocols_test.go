package gateway

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/usage"
)

func TestAICodexCodexSocketAndDevEcoHTTPUseOwnedRoutes(t *testing.T) {
	fresh(t)
	was := usage.PluginAgents
	usage.PluginAgents = func() []usage.Known {
		return []usage.Known{{ID: "codex"}, {ID: "deveco"}}
	}
	t.Cleanup(func() { usage.PluginAgents = was })
	p, err := provider.FromPreset(provider.AICodexGatewayKeyID)
	if err != nil {
		t.Fatal(err)
	}
	p.Key, p.Chat = "enterprise-upstream-fixture", p.Responses
	if err := provider.Save(p); err != nil {
		t.Fatal(err)
	}
	const model = "enterprise-model"
	ref := p.ID + "/" + model
	responses := &respUp{}
	upstream := aicodexRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "Bearer "+p.Key {
			t.Error("upstream did not receive the provider credential")
		}
		if r.Method == http.MethodPost && r.URL.Path == "/v1/responses" {
			w := httptest.NewRecorder()
			responses.ServeHTTP(w, r)
			return w.Result(), nil
		}
		body := ""
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/models":
			body = `{"data":[{"id":"enterprise-model","supported_endpoint_types":["openai","openai-response"]}]}`
		case "POST /v1/chat/completions":
			body = `{"id":"fixture","choices":[{"index":0,"message":{"role":"assistant","content":"enterprise answer"},"finish_reason":"stop"}]}`
		default:
			t.Errorf("unexpected upstream request: %s %s", r.Method, r.URL.Path)
			return &http.Response{StatusCode: http.StatusNotFound, Body: http.NoBody, Request: r}, nil
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)),
			Header: http.Header{"Content-Type": {"application/json"}}, Request: r}, nil
	})
	t.Cleanup(provider.AICodexGatewayHTTPClientForTest(&http.Client{Transport: upstream}))
	if _, err := p.Fetch(t.Context()); err != nil {
		t.Fatal(err)
	}
	enroll := func(id string) string {
		t.Helper()
		var secret string
		if err := access.EnsureAgentKey(id, []string{ref}, func(key string) error {
			secret = key
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		return secret
	}
	codex, deveco := enroll("codex"), enroll("deveco")
	srv, testServer := sockServer(t)
	srv.client.Transport = upstream
	call := func(method, path, secret, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:45001"
		r.Header.Set("Authorization", "Bearer "+secret)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		srv.Front().ServeHTTP(w, r)
		return w
	}
	codexBase, devecoBase := "/agent/codex/v1", "/agent/deveco/v1"
	for path, secret := range map[string]string{codexBase: codex, devecoBase: deveco} {
		if w := call(http.MethodGet, path+"/models", secret, ""); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), ref) {
			t.Errorf("%s does not list the granted model: %d %s", path, w.Code, w.Body)
		}
	}
	chat := `{"model":"` + ref + `","messages":[{"role":"user","content":"fixture"}]}`
	if w := call(http.MethodPost, devecoBase+"/chat/completions", deveco, chat); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "enterprise answer") {
		t.Fatalf("DevEco Chat route failed: %d %s", w.Code, w.Body)
	}
	for _, path := range []string{codexBase + "/chat/completions", codexBase + "/responses/compact", devecoBase + "/chat/completions"} {
		if w := call(http.MethodPost, path, codex, chat); w.Code != http.StatusForbidden {
			t.Errorf("Codex key reached %s: %d", path, w.Code)
		}
	}
	if _, response, err := dialSock(t, testServer, codexBase+"/responses", http.Header{"Authorization": {"Bearer " + deveco}}); err == nil || response == nil || response.StatusCode != http.StatusForbidden {
		t.Fatal("DevEco key was able to open a Codex socket")
	}
	client, _, err := dialSock(t, testServer, codexBase+"/responses", http.Header{"Authorization": {"Bearer " + codex}})
	if err != nil {
		t.Fatal(err)
	}
	turn := strings.Replace(create("", userHi), "fake/m1", ref, 1)
	if got := last(client.turn(turn)); got.Get("type").String() != "response.completed" {
		t.Fatalf("Codex did not receive a Responses turn: %s", got.Raw)
	}
	if err := access.DeleteAgentKey("codex"); err != nil {
		t.Fatal(err)
	}
	if got := last(client.turn(turn)); got.Get("type").String() != "error" || got.Get("status").Int() != http.StatusUnauthorized {
		t.Fatalf("revoked Codex key did not fail its next turn: %s", got.Raw)
	}
	if got := responses.calls(); got != 1 {
		t.Fatalf("expected only one authorized upstream Responses turn, got %d", got)
	}
}
