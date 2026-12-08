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

func TestAgentEnterpriseKeyOnlyServesOwnedLocalModelRoute(t *testing.T) {
	fresh(t)
	const owner = "workbuddy-ai"
	const model = "allowed"
	const other = "ungranted"
	was := usage.PluginAgents
	usage.PluginAgents = func() []usage.Known {
		return []usage.Known{{ID: owner, Names: []string{owner}}, {ID: "workbuddy", Names: []string{"workbuddy"}}}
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
	var inference int
	transport := aicodexRoundTrip(func(r *http.Request) (*http.Response, error) {
		status := http.StatusOK
		var body string
		switch r.URL.Path {
		case "/v1/models":
			body = `{"data":[{"id":"allowed","supported_endpoint_types":["openai"]},{"id":"ungranted","supported_endpoint_types":["openai"]}]}`
		case "/v1/chat/completions":
			inference++
			if r.Header.Get("Authorization") != "Bearer "+p.Key {
				t.Error("local Agent credential was used as an upstream credential")
			}
			body = `{"id":"fixture","choices":[{"index":0,"message":{"role":"assistant","content":"enterprise answer"},"finish_reason":"stop"}]}`
		default:
			t.Errorf("unexpected upstream request path: %s", r.URL.Path)
			status = http.StatusBadRequest
		}
		return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})
	t.Cleanup(provider.AICodexGatewayHTTPClientForTest(&http.Client{Transport: transport}))
	if _, err := p.Fetch(t.Context()); err != nil {
		t.Fatal(err)
	}
	var secret string
	if err := access.EnsureAgentKey(owner, []string{p.ID + "/" + model}, func(key string) error {
		secret = key
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Sharing is enabled for the negative remote check. It must never
	// admit the local Agent credential from another computer.
	if err := access.ConfigureLAN(true, false); err != nil {
		t.Fatal(err)
	}
	srv := New()
	srv.client.Transport = transport
	h := lanGuard(srv.Handler())
	call := func(method, path, id, peer string, forwarded bool) *httptest.ResponseRecorder {
		body := `{"model":"` + id + `","messages":[{"role":"user","content":"fixture"}]}`
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.RemoteAddr = peer
		r.Header.Set("Authorization", "Bearer "+secret)
		r.Header.Set("Content-Type", "application/json")
		if forwarded {
			r.Header.Set("X-Forwarded-For", "192.0.2.3")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	localPeer := "127.0.0.1:45001"
	base := "/agent/" + owner + "/v1"
	chat := "/chat/completions"
	if w := call(http.MethodGet, base+"/models", "", localPeer, false); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), p.ID+"/"+model) || strings.Contains(w.Body.String(), other) {
		t.Fatalf("managed Agent list did not expose only the granted model: %d %s", w.Code, w.Body)
	}
	if w := call(http.MethodPost, base+chat, p.ID+"/"+model, localPeer, false); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "enterprise answer") {
		t.Fatalf("managed Agent inference failed: %d %s", w.Code, w.Body)
	}
	for _, tc := range []struct {
		method, path, id, peer string
		forwarded              bool
	}{
		{http.MethodPost, base + chat, p.ID + "/" + other, localPeer, false},
		{http.MethodGet, "/v1/models", "", localPeer, false},
		{http.MethodGet, "/agent/workbuddy/v1/models", "", localPeer, false},
		{http.MethodGet, base + "/models", "", "192.0.2.3:45001", false},
		{http.MethodGet, base + "/models", "", localPeer, true},
		{http.MethodGet, base + "/magpie/quotas", "", localPeer, false},
	} {
		if w := call(tc.method, tc.path, tc.id, tc.peer, tc.forwarded); w.Code < 400 {
			t.Errorf("credential accepted outside its model/Agent/local permissions: %s %s from %s, forwarded=%t: %d", tc.method, tc.path, tc.peer, tc.forwarded, w.Code)
		}
	}
	if err := access.DeleteAgentKey(owner); err != nil {
		t.Fatal(err)
	}
	if w := call(http.MethodGet, base+"/models", "", localPeer, false); w.Code != http.StatusUnauthorized {
		t.Fatalf("revoked Agent credential fell back to a local default: %d", w.Code)
	}
	if inference != 1 {
		t.Fatalf("expected only one legitimate upstream request, got %d", inference)
	}
}
