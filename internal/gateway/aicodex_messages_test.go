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
	"github.com/yetone/magpie/internal/settings"
	"github.com/yetone/magpie/internal/usage"
)

func TestAICodexMessagesTranslateAndCountLocally(t *testing.T) {
	fresh(t)
	was := usage.PluginAgents
	usage.PluginAgents = func() []usage.Known {
		return []usage.Known{{ID: "claude"}, {ID: "cc-haha"}}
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
	const sensitive = "private-enterprise-fixture"
	if err := settings.Save(settings.Settings{Redact: true, RedactWords: []string{sensitive}}); err != nil {
		t.Fatal(err)
	}
	checkMask := func(payload []byte) {
		t.Helper()
		if strings.Contains(string(payload), sensitive) || !strings.Contains(string(payload), "{{TERM_") {
			t.Errorf("translated prompt did not retain the gateway's masking policy: %s", payload)
		}
	}
	turns := 0
	upstream := aicodexRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "Bearer "+p.Key || r.Header.Get("X-Api-Key") != "" {
			t.Error("enterprise upstream did not receive only its own credential")
		}
		mime, body := "text/event-stream", ""
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/models":
			mime = "application/json"
			body = `{"data":[{"id":"enterprise-chat","supported_endpoint_types":["openai"]},{"id":"enterprise-responses","supported_endpoint_types":["openai-response"]}]}`
		case "POST /v1/responses":
			turns++
			payload, err := io.ReadAll(r.Body)
			if err != nil || gjson.GetBytes(payload, "model").String() != "enterprise-responses" ||
				gjson.GetBytes(payload, "tools.0.name").String() != "read_fixture" || !strings.Contains(gjson.GetBytes(payload, "input").Raw, "read the fixture") {
				t.Errorf("unexpected Responses request: %s (%v)", payload, err)
			}
			checkMask(payload)
			body = sse(
				`data: {"type":"response.output_text.delta","item_id":"msg_1","output_index":0,"content_index":0,"delta":"enterprise answer"}`,
				`data: {"type":"response.completed","response":{"id":"resp_1","model":"enterprise-responses","status":"completed","output":[],"usage":{"input_tokens":5,"output_tokens":2}}}`,
			)
		case "POST /v1/chat/completions":
			turns++
			payload, err := io.ReadAll(r.Body)
			if err != nil || gjson.GetBytes(payload, "model").String() != "enterprise-chat" || gjson.GetBytes(payload, "tools.0.function.name").String() != "read_fixture" {
				t.Errorf("unexpected Chat request: %s (%v)", payload, err)
			}
			checkMask(payload)
			body = sse(
				`data: {"id":"chatcmpl_1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_fixture","type":"function","function":{"name":"read_fixture","arguments":"{\"path\":\"fixture.txt\"}"}}]},"finish_reason":null}]}`,
				`data: {"id":"chatcmpl_1","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
				`data: [DONE]`,
			)
		default:
			t.Errorf("unexpected upstream request: %s %s", r.Method, r.URL.Path)
			return &http.Response{StatusCode: http.StatusNotFound, Body: http.NoBody, Request: r}, nil
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)),
			Header: http.Header{"Content-Type": {mime}}, Request: r}, nil
	})
	t.Cleanup(provider.AICodexGatewayHTTPClientForTest(&http.Client{Transport: upstream}))
	if _, err := p.Fetch(t.Context()); err != nil {
		t.Fatal(err)
	}
	chat, responses := p.ID+"/enterprise-chat", p.ID+"/enterprise-responses"
	keys, secrets := newCaller(t, "Messages fixture", "Unrestricted fixture")
	if _, err := access.Update("models-key", access.Change{Key: keys[0].ID, Models: []string{responses}}); err != nil {
		t.Fatal(err)
	}
	srv := New()
	srv.client.Transport = upstream
	handler := srv.Front()
	call := func(method, path, secret, model string, forwarded bool) *httptest.ResponseRecorder {
		body := `{"model":"` + model + `","stream":true,"max_tokens":32,"messages":[{"role":"user","content":"read the fixture ` + sensitive + `"}],"tools":[{"name":"read_fixture","input_schema":{"type":"object","properties":{"path":{"type":"string"}}}}]}`
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.RemoteAddr = "127.0.0.1:45001"
		r.Header.Set("X-Api-Key", secret)
		r.Header.Set("Anthropic-Version", "2023-06-01")
		r.Header.Set("Content-Type", "application/json")
		if forwarded {
			r.Header.Set("X-Forwarded-For", "192.0.2.3")
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}

	// The manual path and dedicated Agent path share the same model entitlement.
	if w := call(http.MethodPost, "/v1/messages", secrets[0], responses, false); w.Code != http.StatusOK ||
		!strings.Contains(w.Body.String(), "event: message_start") || !strings.Contains(w.Body.String(), "enterprise answer") {
		t.Fatalf("a locally granted Responses-only model did not produce a Messages stream: %d %s", w.Code, w.Body)
	}
	for _, owner := range []string{"claude", "cc-haha"} {
		var secret string
		if err := access.EnsureAgentKey(owner, []string{chat}, func(key string) error {
			secret = key
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		base := "/agent/" + owner + "/v1"
		if w := call(http.MethodPost, base+"/messages", secret, chat, false); w.Code != http.StatusOK ||
			!strings.Contains(w.Body.String(), `"type":"tool_use"`) || !strings.Contains(w.Body.String(), `"type":"input_json_delta"`) ||
			!strings.Contains(w.Body.String(), `"stop_reason":"tool_use"`) {
			t.Fatalf("%s did not receive the translated tool stream: %d %s", owner, w.Code, w.Body)
		}
		if w := call(http.MethodPost, base+"/messages/count_tokens", secret, chat, false); w.Code != http.StatusOK ||
			gjson.GetBytes(w.Body.Bytes(), "input_tokens").Int() <= 0 {
			t.Fatalf("%s did not get a local count: %d %s", owner, w.Code, w.Body)
		}
		for _, path := range []string{"/v1/messages", "/agent/deveco/v1/messages", base + "/chat/completions"} {
			if w := call(http.MethodPost, path, secret, chat, false); w.Code < 400 {
				t.Errorf("%s key was accepted on %s: %d", owner, path, w.Code)
			}
		}
		for _, path := range []string{"/messages", "/messages/count_tokens"} {
			if w := call(http.MethodPost, base+path, secret, responses, false); w.Code < 400 {
				t.Errorf("%s key was accepted for an ungranted model on %s: %d", owner, path, w.Code)
			}
		}
		if w := call(http.MethodPost, base+"/messages", secret, chat, true); w.Code < 400 {
			t.Errorf("%s key was accepted through a forwarder: %d", owner, w.Code)
		}
		if err := access.DeleteAgentKey(owner); err != nil {
			t.Fatal(err)
		}
		if w := call(http.MethodPost, base+"/messages", secret, chat, false); w.Code != http.StatusUnauthorized {
			t.Errorf("revoked %s key was not denied: %d", owner, w.Code)
		}
	}
	for _, key := range []string{"", Token, secrets[1]} {
		for _, path := range []string{"/v1/messages", "/v1/messages/count_tokens"} {
			if w := call(http.MethodPost, path, key, responses, false); w.Code != http.StatusForbidden {
				t.Errorf("unscoped caller was not denied on %s: %d", path, w.Code)
			}
		}
	}
	if turns != 3 {
		t.Fatalf("expected three inference requests and no upstream token counting; got %d requests", turns)
	}
}
