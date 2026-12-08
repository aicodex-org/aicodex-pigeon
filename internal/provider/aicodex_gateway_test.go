package provider

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

type aicodexModelRoundTrip func(*http.Request) (*http.Response, error)

func (f aicodexModelRoundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestAICodexGatewayNormalizesTrustedBase(t *testing.T) {
	got, err := NormalizeAICodexServer(" https://Enterprise.Example:443/prefix/v1/ ")
	if err != nil || got != "https://enterprise.example/prefix" {
		t.Fatalf("NormalizeAICodexServer = %q, %v", got, err)
	}
	for _, base := range []string{
		"http://enterprise.example", "https://my.localhost", "https://localhost.",
		"https://127.0.0.1:9545", "https://[::ffff:127.0.0.1]", "https://[::]",
		"https://enterprise.example/path/../other", "https://enterprise.example/%2fother",
		"https://enterprise.example/prefix/v1/v1/",
		"https://user:secret@enterprise.example/", "https://enterprise.example/?key=value",
	} {
		if _, err := NormalizeAICodexServer(base); err == nil {
			t.Errorf("accepted unsupported server %q", base)
		}
	}
}

func TestAICodexGatewayProfileStaysOnThisDevice(t *testing.T) {
	isolate(t)
	const server = "https://gateway.example/work"
	if err := ConfigureAICodexGateway(server); err != nil {
		t.Fatal(err)
	}
	f, err := read()
	if err != nil {
		t.Fatal(err)
	}
	i, local := aicodexProfile(f)
	if i < 0 || local.AICodexServer != server || !local.ThisDevice {
		t.Fatal("configuring the gateway did not create a device-local sign-in profile")
	}
	providers, order := SyncedOnly(f.Providers, []string{AICodexGatewayID})
	if _, synced := find(providers, AICodexGatewayID); synced || len(order) != 0 {
		t.Fatal("the enterprise sign-in profile was included in sync")
	}
}

func TestAICodexGatewayConfigurePreservesExistingCustomProvider(t *testing.T) {
	isolate(t)
	legacy := Provider{ID: AICodexGatewayID, Key: "legacy-key", Chat: "https://legacy.example/v1"}
	if err := store(file{Providers: []Provider{legacy}}); err != nil {
		t.Fatal(err)
	}
	const server = "https://gateway.example"
	if err := ConfigureAICodexGateway(server); err == nil {
		t.Fatal("sign-in configuration replaced an existing custom provider")
	}
	if err := Rename(legacy.ID, "legacy-gateway"); err != nil {
		t.Fatalf("the existing custom provider could not move off the reserved ID: %v", err)
	}
	if err := ConfigureAICodexGateway(server); err != nil {
		t.Fatalf("sign-in configuration failed after the legacy provider was renamed: %v", err)
	}
	saved := storedFile()
	if p, ok := find(saved.Providers, "legacy-gateway"); !ok || p.Key != legacy.Key || p.Chat != legacy.Chat {
		t.Fatal("moving the existing provider did not preserve its credentials and endpoint")
	}
	if _, p := aicodexProfile(saved); p.AICodexServer != server {
		t.Fatal("enterprise sign-in did not reserve its own profile after the rename")
	}
	if err := Rename(AICodexGatewayID, "other-gateway"); err == nil {
		t.Fatal("an enterprise sign-in profile could be moved off its reserved ID")
	}
	if err := Rename("legacy-gateway", AICodexGatewayID); err == nil {
		t.Fatal("a custom provider could take the enterprise sign-in ID")
	}
}

func TestAICodexGatewayCatalogAuthorizesOnlyListedSupportedModels(t *testing.T) {
	p, err := FromPreset(AICodexGatewayKeyID)
	if err != nil {
		t.Fatal(err)
	}
	p.Responses, p.Chat = "https://gateway.example/prefix/v1", "https://gateway.example/prefix/v1"
	p.Key = "synthetic-inside-key"
	t.Cleanup(AICodexGatewayHTTPClientForTest(&http.Client{Transport: aicodexModelRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() != "https://gateway.example/prefix/v1/models" || r.Header.Get("Authorization") != "Bearer synthetic-inside-key" {
			t.Errorf("unexpected catalog request %s %v", r.URL, r.Header)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"data":[
			{"id":"reasoning","supported_endpoint_types":["openai-response"]},
			{"id":"chat","supported_endpoint_types":["openai"]},
			{"id":"unsupported","supported_endpoint_types":["anthropic"]},
			{"id":"unknown"}]}`))}, nil
	})}))
	t.Cleanup(func() {
		aicodexCatalogs.Lock()
		delete(aicodexCatalogs.list, p.ID)
		aicodexCatalogs.Unlock()
	})
	ctx := t.Context()
	if models, err := p.Fetch(ctx); err != nil || len(models) != 2 {
		t.Fatalf("Fetch = %#v, %v", models, err)
	}
	if got := p.ListedAPIs("reasoning"); !slices.Equal(got, []Protocol{Responses}) {
		t.Fatalf("reasoning APIs = %v, want [%s]", got, Responses)
	}
	p.Models = []string{"reasoning", "unsupported"}
	if got := p.Exposed(); len(got) != 1 || got[0].ID != "reasoning" {
		t.Fatalf("Exposed = %#v; manually selected unsupported model must stay hidden", got)
	}
	if !p.AICodexModelAuthorized("reasoning") || p.AICodexModelAuthorized("unsupported") || p.AICodexModelAuthorized("chat") {
		t.Fatal("entitlement checks escaped the live directory or explicit selection")
	}
	if p.SocketMode() != "" || p.CarriesCompaction() || len(Fallbacks(p)) != 0 {
		t.Fatal("the initial enterprise protocol policy enabled a secondary route")
	}

	body := []byte(`{"model":"reasoning"}`)
	req, err := http.NewRequest(http.MethodPost, p.Responses+"/responses", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header["authorization"] = []string{"local key"}
	req.Header.Set("x-api-key", "local alternate key")
	if p.Sign(ctx, req, Responses, body) == nil {
		t.Fatal("a request with no inbound authorization grant received its credential")
	}
	ctx = WithAICodexInference(ctx, p.ID, "reasoning")
	if p.Sign(ctx, req, Responses, []byte(`{"model":"unauthorized"}`)) == nil {
		t.Fatal("a different model used the active grant")
	}
	if err := p.Sign(ctx, req, Responses, body); err != nil {
		t.Fatal(err)
	}
	if got := req.Header.Get("Authorization"); got != "Bearer synthetic-inside-key" || req.Header["authorization"] != nil || req.Header.Get("x-api-key") != "" {
		t.Fatalf("provider did not bind the expected credential exclusively: %v", req.Header)
	}
	req.URL.Host = "other.example"
	if _, err := p.Do(nil, req); err == nil {
		t.Fatal("a mutating caller can send the signed request to another destination")
	}

	stale := p
	stale.Key = "new-key-after-rotation"
	if stale.AICodexModelAuthorized("reasoning") || stale.AICodexHistoryScope() == p.AICodexHistoryScope() {
		t.Fatal("changing the key retained authorization or history from the previous key")
	}
	aicodexCatalogs.Lock()
	entry := aicodexCatalogs.list[p.ID]
	entry.at = time.Now().Add(-aicodexListRenew - time.Second)
	aicodexCatalogs.list[p.ID] = entry
	aicodexCatalogs.Unlock()
	if newListUsable(p) || !p.AICodexModelAuthorized("reasoning") {
		t.Fatal("background renewal must start before the current directory expires")
	}
	aicodexCatalogs.Lock()
	entry.at = time.Now().Add(-aicodexListLifetime - time.Second)
	aicodexCatalogs.list[p.ID] = entry
	aicodexCatalogs.Unlock()
	if p.AICodexModelAuthorized("reasoning") || len(p.Exposed()) != 0 {
		t.Fatal("an expired entitlement remained exposed")
	}
}

func TestAICodexGatewayCatalogDistinguishesEmptyAndUnsupportedModels(t *testing.T) {
	p, err := FromPreset(AICodexGatewayKeyID)
	if err != nil {
		t.Fatal(err)
	}
	p.Chat, p.Responses = "https://gateway.example/v1", "https://gateway.example/v1"
	p.Key = "synthetic-catalog-key"
	_, generation, ok := p.aicodexCatalogIdentity()
	if !ok {
		t.Fatal("fixture has no catalog identity")
	}
	t.Cleanup(func() {
		aicodexCatalogs.Lock()
		delete(aicodexCatalogs.list, p.ID)
		aicodexCatalogs.Unlock()
	})
	for _, tc := range []struct {
		name, body, status string
		httpStatus         int
		ready              bool
	}{
		{"only unsupported protocols", `{"data":[{"id":"native-only","supported_endpoint_types":["anthropic"]}]}`, "model_protocol_unsupported", http.StatusOK, true},
		{"protocol not declared", `{"data":[{"id":"unknown-protocol"}]}`, "model_protocol_unsupported", http.StatusOK, true},
		{"empty gateway catalog", `{"data":[]}`, "", http.StatusOK, true},
		{"malformed catalog", `{"error":"unavailable"}`, "model_refresh_failed", http.StatusOK, false},
		{"gateway refuses the request", `{"error":"forbidden"}`, "model_refresh_failed", http.StatusForbidden, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Cleanup(AICodexGatewayHTTPClientForTest(&http.Client{Transport: aicodexModelRoundTrip(func(*http.Request) (*http.Response, error) {
				return &http.Response{StatusCode: tc.httpStatus, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})}))
			models, err := p.Fetch(t.Context())
			if (err == nil) != tc.ready || len(models) != 0 {
				t.Fatalf("Fetch returned %d models and error %v, want zero models and ready=%v", len(models), err, tc.ready)
			}
			_, _, ready, status := readAICodexCatalog(p.ID, generation)
			if ready != tc.ready || status != tc.status {
				t.Fatalf("catalog ready=%v status=%q, want ready=%v status=%q", ready, status, tc.ready, tc.status)
			}
		})
	}
}

func TestAICodexGatewayAPIKeyTestsUseDraftWithoutReplacingLiveCatalog(t *testing.T) {
	isolate(t)
	p, err := FromPreset(AICodexGatewayKeyID)
	if err != nil {
		t.Fatal(err)
	}
	p.Key = "saved-test-key"
	p.Chat = p.Responses
	var probed []string
	t.Cleanup(AICodexGatewayHTTPClientForTest(&http.Client{Transport: aicodexModelRoundTrip(func(r *http.Request) (*http.Response, error) {
		var body string
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/models":
			switch r.Header.Get("Authorization") {
			case "Bearer saved-test-key":
				body = `{"data":[{"id":"saved-model","supported_endpoint_types":["openai"]}]}`
			case "Bearer draft-test-key":
				body = `{"data":[{"id":"draft-model","supported_endpoint_types":["openai","openai-response"]}]}`
			}
		case "POST /v1/chat/completions", "POST /v1/responses":
			payload, _ := io.ReadAll(r.Body)
			if r.Header.Get("Authorization") != "Bearer draft-test-key" || !strings.Contains(string(payload), `"model":"draft-model"`) {
				t.Errorf("test sent the wrong draft key or model to %s", r.URL.Path)
			}
			probed = append(probed, r.URL.Path)
			return &http.Response{StatusCode: http.StatusPaymentRequired, Header: http.Header{"Content-Type": {"application/json"}},
				Body: io.NopCloser(strings.NewReader(`{"error":{"message":"test response"}}`))}, nil
		default:
			t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}))
	t.Cleanup(func() {
		aicodexCatalogs.Lock()
		delete(aicodexCatalogs.list, p.ID)
		aicodexCatalogs.Unlock()
	})
	if _, err := p.Fetch(t.Context()); err != nil || !p.AICodexModelAuthorized("saved-model") {
		t.Fatalf("could not establish the saved catalog: %v", err)
	}
	draft := p
	draft.Key = "draft-test-key"
	if got := draft.Test(t.Context()); len(got) != 2 || got[0].Status != http.StatusPaymentRequired || got[1].Status != http.StatusPaymentRequired {
		t.Fatalf("endpoint tests: %+v", got)
	}
	if len(probed) != 2 || !slices.Contains(probed, "/v1/chat/completions") || !slices.Contains(probed, "/v1/responses") {
		t.Fatalf("probed endpoints = %v", probed)
	}
	if got := draft.TestModels(t.Context(), []string{"saved-model", "draft-model"}); len(got) != 2 || got[0].Status != 0 || got[0].Error == "" || got[1].Status != http.StatusPaymentRequired || len(probed) != 3 {
		t.Fatalf("model tests: %+v, endpoints: %v", got, probed)
	}
	if !p.AICodexModelAuthorized("saved-model") || draft.AICodexModelAuthorized("draft-model") {
		t.Fatal("testing the draft changed the live catalog")
	}
}

func TestAICodexGatewayCatalogFailureWithdrawsModels(t *testing.T) {
	p, err := FromPreset(AICodexGatewayKeyID)
	if err != nil {
		t.Fatal(err)
	}
	p.Key = "synthetic-revocable-key"
	t.Cleanup(func() {
		aicodexCatalogs.Lock()
		delete(aicodexCatalogs.list, p.ID)
		aicodexCatalogs.Unlock()
	})
	count := 0
	t.Cleanup(AICodexGatewayHTTPClientForTest(&http.Client{Transport: aicodexModelRoundTrip(func(*http.Request) (*http.Response, error) {
		count++
		if count == 1 {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"data":[{"id":"model","supported_endpoint_types":["openai-response"]}]}`))}, nil
		}
		return &http.Response{StatusCode: http.StatusForbidden, Body: http.NoBody}, nil
	})}))
	if _, err := p.Fetch(t.Context()); err != nil || !p.AICodexModelAuthorized("model") {
		t.Fatalf("the initial catalog failed to authorize model: %v", err)
	}
	if _, err := p.Fetch(t.Context()); err == nil || p.AICodexModelAuthorized("model") {
		t.Fatal("fetching a revoked account left the old list in service")
	}

	aicodexCatalogFetch <- struct{}{}
	defer func() { <-aicodexCatalogFetch }()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := p.Fetch(ctx); !errors.Is(err, context.Canceled) || count != 2 {
		t.Fatalf("refresh waiting for another request could not be canceled: %v (calls %d)", err, count)
	}
}

func TestAICodexGatewayStopsAlreadySignedRequestsAfterKeyRotation(t *testing.T) {
	isolate(t)
	p, err := FromPreset(AICodexGatewayKeyID)
	if err != nil {
		t.Fatal(err)
	}
	p.Key = "before-rotation"
	if err := Save(p); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		aicodexCatalogs.Lock()
		delete(aicodexCatalogs.list, p.ID)
		aicodexCatalogs.Unlock()
	})
	turns := 0
	t.Cleanup(AICodexGatewayHTTPClientForTest(&http.Client{Transport: aicodexModelRoundTrip(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/v1/models" {
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(
				`{"data":[{"id":"fixture","supported_endpoint_types":["openai-response"]}]}`,
			))}, nil
		}
		turns++
		return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
	})}))
	if _, err := p.Fetch(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx := WithAICodexInference(t.Context(), p.ID, "fixture")
	body := []byte(`{"model":"fixture","input":"hello"}`)
	signed := func() *http.Request {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.Responses+"/responses", strings.NewReader(string(body)))
		if err != nil {
			t.Fatal(err)
		}
		if err := p.Sign(ctx, req, Responses, body); err != nil {
			t.Fatal(err)
		}
		return req
	}
	res, err := p.Do(nil, signed())
	if err != nil {
		t.Fatalf("a signed request with the current key failed: %v", err)
	}
	res.Body.Close()
	queued := signed()
	current := p
	current.Key = "after-rotation"
	if err := Save(current); err != nil {
		t.Fatal(err)
	}
	res, err = p.Do(nil, queued)
	if res != nil {
		res.Body.Close()
	}
	if err == nil || turns != 1 {
		t.Fatalf("request with the replaced key was sent: err=%v, upstream turns=%d", err, turns)
	}
}

func TestAICodexGatewayOnlyExpiredCredentialsTriggerRetry(t *testing.T) {
	for _, tt := range []struct {
		body    string
		expired bool
	}{
		{`{"error":{"code":"auth_center_jwt_expired","message":"expired"}}`, true},
		{`{"code":"auth_center_access_token_expired"}`, true},
		{`{"error":{"code":"auth_center_jwt_unmapped"}}`, false},
		{`{"error":{"code":"auth_center_access_token_wrong_audience"}}`, false},
		{`{"error":{"code":"insufficient_quota"}}`, false},
	} {
		res := &http.Response{Body: io.NopCloser(strings.NewReader(tt.body))}
		if aicodexExpiredCredential(res) != tt.expired {
			t.Errorf("wrong expired classification for %s", tt.body)
		}
		got, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || string(got) != tt.body {
			t.Fatalf("credential classification changed the response body: %q, %v", got, err)
		}
	}
}
