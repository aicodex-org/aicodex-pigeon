package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
)

type aicodexRoundTrip func(*http.Request) (*http.Response, error)

func (f aicodexRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// The enterprise route is admitted through the real gateway, with only
// network transport replaced. An unreachable enterprise provider cannot
// send the prompt to the configured fallback.
func TestAICodexEnterpriseRoute(t *testing.T) {
	fresh(t)
	p, err := provider.FromPreset(provider.AICodexGatewayKeyID)
	if err != nil {
		t.Fatal(err)
	}
	p.Key, p.Chat = "enterprise-upstream-fixture", p.Responses
	if err := provider.Save(p); err != nil {
		t.Fatal(err)
	}
	external := provider.Provider{ID: "ordinary", Chat: "https://ordinary.example/v1", Key: "other-fixture", Models: []string{"test-model"}}
	if err := provider.Save(external); err != nil {
		t.Fatal(err)
	}
	s := settings.Load()
	s.Fallback = []string{external.ID + "/test-model"}
	if err := settings.Save(s); err != nil {
		t.Fatal(err)
	}

	status := http.StatusOK
	var inference, escaped int
	rt := aicodexRoundTrip(func(r *http.Request) (*http.Response, error) {
		reply := func(code int, body string) (*http.Response, error) {
			return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body)),
				Header: http.Header{"Content-Type": {"application/json"}}, Request: r}, nil
		}
		if r.URL.Hostname() == "ordinary.example" {
			escaped++
			return reply(http.StatusBadGateway, `{"error":{"message":"wrong destination"}}`)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer "+p.Key {
			t.Errorf("request %s lacks the bound enterprise credential", r.URL.Path)
		}
		switch r.URL.Path {
		case "/v1/models":
			return reply(http.StatusOK, `{"data":[{"id":"test-model","supported_endpoint_types":["openai","openai-response"]}]}`)
		case "/v1/chat/completions":
			var body struct{ Model string }
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Model != "test-model" {
				t.Errorf("upstream body names %q with error %v", body.Model, err)
			}
			inference++
			if status != http.StatusOK {
				return reply(status, `{"error":{"message":"test gateway rejection"}}`)
			}
			return reply(http.StatusOK, `{"id":"aicodex-test","choices":[{"index":0,"message":{"role":"assistant","content":"enterprise answer"},"finish_reason":"stop"}]}`)
		default:
			t.Errorf("unexpected upstream path %s", r.URL.Path)
			return reply(http.StatusBadGateway, `{"error":{"message":"unexpected endpoint"}}`)
		}
	})
	t.Cleanup(provider.AICodexGatewayHTTPClientForTest(&http.Client{Transport: rt}))
	if _, err := p.Fetch(t.Context()); err != nil {
		t.Fatal(err)
	}
	ref := p.ID + "/test-model"
	history := aicodexHistoryFor(p, "test-model")
	parent := context.WithValue(t.Context(), aicodexAskedKey{}, aicodexAsked{model: ref, history: history})
	parent = context.WithValue(parent, aicodexRouteKey{}, aicodexRoute{providerID: p.ID, model: "test-model", history: history})
	if _, err := aicodexSignContext(parent, p, provider.Chat, "/chat/completions"); err != nil {
		t.Fatalf("the original enterprise request must remain authorized: %v", err)
	}
	if _, err := aicodexSignContext(ownAsk(parent), p, provider.Chat, "/chat/completions"); !errors.Is(err, errAICodexRoute) {
		t.Fatalf("an auxiliary request inherited the original enterprise route: %v", err)
	}
	mixed := provider.Group{ID: "fixture-mixed", Name: "Fixture Mixed", Members: []string{external.ID + "/test-model", ref}, Unlists: true}
	if err := provider.SaveGroup(mixed); err != nil {
		t.Fatal(err)
	}
	pattern := provider.Group{ID: "fixture-pattern", Name: "Fixture Pattern", Match: []string{"*/test-model"}}
	if err := provider.SaveGroup(pattern); err != nil {
		t.Fatal(err)
	}
	if _, members, ok := provider.FindGroup(pattern.Ref()); !ok || len(members) != 1 || members[0].Provider.ID != external.ID {
		t.Fatal("an existing pattern group acquired an enterprise member")
	}
	keys, secrets := newCaller(t, "Enterprise", "Unrestricted")
	if _, err := access.Update("models-key", access.Change{Key: keys[0].ID, Models: []string{p.ID + "/*"}}); err != nil {
		t.Fatal(err)
	}
	if _, err := access.Update("aliases-key", access.Change{Key: keys[0].ID, Aliases: map[string]string{"my-allowed-model": ref}}); err != nil {
		t.Fatal(err)
	}
	server := New()
	server.client.Transport = rt
	h := server.Handler()
	request := func(method, path, model, key, peer string) *httptest.ResponseRecorder {
		t.Helper()
		body := `{"model":"` + model + `","messages":[{"role":"user","content":"enterprise prompt"}]}`
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.RemoteAddr = peer
		req.Header.Set("Content-Type", "application/json")
		if peer == "127.0.0.1:46101" {
			req.Header.Set("X-Forwarded-For", "192.0.2.9")
		}
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w
	}
	localPeer := "127.0.0.1:46100"
	if w := request(http.MethodGet, "/v1/models", "", secrets[1], localPeer); w.Code != http.StatusOK ||
		!strings.Contains(w.Body.String(), "ordinary/test-model") || strings.Contains(w.Body.String(), mixed.Ref()) {
		t.Fatalf("a blocked mixed group hid an ordinary model or remained listed: %d %s", w.Code, w.Body)
	}
	for _, test := range []struct{ name, key, peer, model string }{
		{"anonymous loopback", "", localPeer, ref},
		{"unrestricted managed key", secrets[1], localPeer, ref},
		{"remote client with enterprise key", secrets[0], "192.0.2.9:46100", ref},
		{"forwarded client with enterprise key", secrets[0], "127.0.0.1:46101", ref},
		{"unknown explicit model", secrets[0], localPeer, p.ID + "/unknown"},
	} {
		w := request(http.MethodPost, "/v1/chat/completions", test.model, test.key, test.peer)
		if w.Code != http.StatusForbidden && w.Code != http.StatusNotFound {
			t.Errorf("%s: got %d: %s", test.name, w.Code, w.Body)
		}
		listed := request(http.MethodGet, "/v1/models", "", test.key, test.peer)
		if test.name != "unknown explicit model" && strings.Contains(listed.Body.String(), p.ID) {
			t.Errorf("%s can read enterprise models: %s", test.name, listed.Body)
		}
	}
	if inference != 0 || escaped != 0 {
		t.Fatalf("denied requests reached an upstream: enterprise=%d other=%d", inference, escaped)
	}
	if w := request(http.MethodGet, "/v1/models", "", secrets[0], localPeer); w.Code != 200 || !strings.Contains(w.Body.String(), "my-allowed-model") {
		t.Fatalf("authorized alias not offered: %d %s", w.Code, w.Body)
	}
	for _, model := range []string{ref, "my-allowed-model"} {
		if w := request(http.MethodPost, "/v1/chat/completions", model, secrets[0], localPeer); w.Code != 200 || !strings.Contains(w.Body.String(), "enterprise answer") {
			t.Fatalf("authorized model %q failed: %d %s", model, w.Code, w.Body)
		}
	}
	status = http.StatusTooManyRequests
	if w := request(http.MethodPost, "/v1/chat/completions", ref, secrets[0], localPeer); w.Code != status {
		t.Fatalf("enterprise rate limit = %d: %s", w.Code, w.Body)
	}
	status = http.StatusServiceUnavailable
	if w := request(http.MethodPost, "/v1/chat/completions", ref, secrets[0], localPeer); w.Code != status {
		t.Fatalf("enterprise outage = %d: %s", w.Code, w.Body)
	}
	if err := provider.SetOff(p.ID, true); err != nil {
		t.Fatal(err)
	}
	if w := request(http.MethodPost, "/v1/chat/completions", ref, secrets[0], localPeer); w.Code < 400 {
		t.Fatalf("disabled enterprise route = %d: %s", w.Code, w.Body)
	}
	if inference != 4 || escaped != 0 {
		t.Fatalf("unexpected tries: enterprise=%d other=%d", inference, escaped)
	}
}

func TestAICodexSocketHistoryIsBoundToTheSession(t *testing.T) {
	s := &responsesSocket{}
	s.keep("resp-enterprise", "aicodex-gateway/test-model\x00account-A", nil, []json.RawMessage{json.RawMessage(`{"role":"user","content":"private conversation"}`)}, nil)
	for _, scope := range []string{"", "aicodex-gateway/test-model\x00account-B", "aicodex-gateway/other-model\x00account-A"} {
		if _, ok := s.held("resp-enterprise", scope); ok {
			t.Errorf("history outside the original session accessible with scope %q", scope)
		}
	}
	if _, ok := s.held("resp-enterprise", "aicodex-gateway/test-model\x00account-A"); !ok {
		t.Errorf("the original session cannot continue")
	}
}
