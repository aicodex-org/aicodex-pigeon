package gateway

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/tidwall/gjson"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/usage"
)

func TestWorkBuddyAIChatReachesResponsesOnlyEnterpriseModel(t *testing.T) {
	fresh(t)
	known := usage.PluginAgents
	usage.PluginAgents = func() []usage.Known {
		return []usage.Known{{ID: "workbuddy-ai", Names: []string{"workbuddy-ai"}}}
	}
	t.Cleanup(func() { usage.PluginAgents = known })

	p, err := provider.FromPreset(provider.AICodexGatewayKeyID)
	if err != nil {
		t.Fatal(err)
	}
	p.Key = "upstream-workbuddy-test"
	if err := provider.Save(p); err != nil {
		t.Fatal(err)
	}
	model := "enterprise-reasoner"
	ref := p.ID + "/" + model
	turns := 0
	transport := aicodexRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "Bearer "+p.Key || r.Header.Get("X-Api-Key") != "" {
			t.Error("upstream request did not carry only the enterprise provider credential")
		}
		code, mime, body := http.StatusOK, "application/json", ""
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/models":
			body = `{"data":[{"id":"enterprise-reasoner","supported_endpoint_types":["openai-response"]}]}`
		case "POST /v1/responses":
			turns++
			payload, err := io.ReadAll(r.Body)
			if err != nil || gjson.GetBytes(payload, "model").String() != model || !strings.Contains(gjson.GetBytes(payload, "input").Raw, "workbuddy prompt") {
				t.Errorf("unexpected translated Responses request: %s (%v)", payload, err)
			}
			mime = "text/event-stream"
			body = sse(
				`data: {"type":"response.output_text.delta","item_id":"msg_1","output_index":0,"content_index":0,"delta":"enterprise answer"}`,
				`data: {"type":"response.completed","response":{"id":"resp_1","model":"enterprise-reasoner","status":"completed","output":[],"usage":{"input_tokens":5,"output_tokens":2}}}`,
			)
		default:
			t.Errorf("unexpected upstream request %s %s", r.Method, r.URL.Path)
			code, body = http.StatusNotFound, `{"error":{"message":"unexpected endpoint"}}`
		}
		return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body)),
			Header: http.Header{"Content-Type": {mime}}, Request: r}, nil
	})
	t.Cleanup(provider.AICodexGatewayHTTPClientForTest(&http.Client{Transport: transport}))
	if _, err := p.Fetch(t.Context()); err != nil {
		t.Fatal(err)
	}
	keys, secrets := newCaller(t, "WorkBuddy fixture")
	if _, err := access.Update("models-key", access.Change{Key: keys[0].ID, Models: []string{ref}}); err != nil {
		t.Fatal(err)
	}
	server := New()
	server.client.Transport = transport
	handler := lanGuard(server.Handler())
	chat := func(key string) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/agent/workbuddy-ai/v1/chat/completions", strings.NewReader(
			`{"model":"`+ref+`","stream":true,"messages":[{"role":"user","content":"workbuddy prompt"}]}`))
		req.RemoteAddr = "127.0.0.1:46100"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+key)
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, req)
		return out
	}
	if w := chat(TokenFor("workbuddy-ai")); w.Code != http.StatusForbidden || turns != 0 {
		t.Fatalf("the default WorkBuddy key reached an enterprise route: %d (%d upstream calls)", w.Code, turns)
	}
	if w := chat(secrets[0]); w.Code != http.StatusOK || turns != 1 ||
		!strings.Contains(w.Body.String(), "chat.completion.chunk") || !strings.Contains(w.Body.String(), "enterprise answer") {
		t.Fatalf("WorkBuddy did not get a translated enterprise Chat stream: %d (%d upstream calls): %s", w.Code, turns, w.Body)
	}
}
