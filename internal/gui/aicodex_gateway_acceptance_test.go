package gui

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pelletier/go-toml/v2"

	"github.com/yetone/magpie/internal/access"
	"github.com/yetone/magpie/internal/agent"
	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/provider"
	"github.com/yetone/magpie/internal/settings"
	"github.com/yetone/magpie/internal/testenv"
)

const (
	enterpriseOrigin = "https://gateway.example.com"
	enterpriseAPI    = "/api/v2/auth/oidc/pigeon"
	enterpriseModel  = "enterprise-responses"
	enterpriseScope  = "openid profile offline_access aicodex.gateway"
	enterpriseAud    = "urn:aicodex:resource:gateway"
	enterpriseCode   = "synthetic-authorization-code"
	enterpriseAccess = "synthetic-enterprise-access"
	enterpriseRenew  = "synthetic-enterprise-refresh"
)

// enterpriseFixture is a local TLS service for the independent Pigeon login,
// model catalog and Responses runtime. It can withdraw models and answers so
// callers have to distinguish expiration, lack of entitlement and a failed turn.
type enterpriseFixture struct {
	t           *testing.T
	apiKey      string
	challengeMu sync.Mutex
	challenge   string
	redirect    string
	signed      atomic.Bool
	renewals    atomic.Int32
	turns       atomic.Int32
	noModels    atomic.Bool
	unavailable atomic.Bool
}

func (f *enterpriseFixture) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch r.Method + " " + r.URL.Path {
	case "GET " + enterpriseAPI + "/configuration":
		f.write(w, map[string]string{
			"issuer": enterpriseOrigin, "authorization_endpoint": enterpriseOrigin + "/authorize",
			"token_endpoint": enterpriseOrigin + "/token", "client_id": "aicodex-pigeon",
			"scope": enterpriseScope, "resource": enterpriseAud,
		})
	case "GET /authorize":
		f.authorize(w, r)
	case "POST /token":
		f.token(w, r)
	case "POST " + enterpriseAPI + "/bootstrap":
		if !f.validBearer(w, r) {
			return
		}
		f.write(w, map[string]string{"subject": "enterprise-fixture-subject", "display_name": "Fixture enterprise account"})
	case "GET /v1/models":
		if !f.validBearer(w, r) {
			return
		}
		models := []map[string]any{}
		if !f.noModels.Load() {
			models = append(models,
				map[string]any{"id": enterpriseModel, "supported_endpoint_types": []string{"openai-response"}},
				map[string]any{"id": "fixture-unsupported", "supported_endpoint_types": []string{"fixture-unknown"}},
			)
		}
		f.write(w, map[string]any{"object": "list", "data": models})
	case "POST /v1/responses":
		f.responses(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (f *enterpriseFixture) write(w http.ResponseWriter, value any) {
	if err := json.NewEncoder(w).Encode(value); err != nil {
		f.t.Errorf("write fixture: %v", err)
	}
}

// authorize acts as the consented browser hop. The callback is the actual
// listener chosen by the client, with the original state returned intact.
func (f *enterpriseFixture) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	redirect, err := url.Parse(q.Get("redirect_uri"))
	if err != nil || redirect.Scheme != "http" || redirect.Hostname() != "127.0.0.1" ||
		redirect.Port() == "" || q.Get("client_id") != "aicodex-pigeon" ||
		q.Get("resource") != enterpriseAud || q.Get("scope") != enterpriseScope ||
		q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" ||
		q.Get("state") == "" || q.Get("nonce") == "" || q.Get("code_challenge") == "" {
		f.t.Error("authorization did not contain the independent client, loopback callback and S256 challenge")
		http.Error(w, "malformed fixture authorization", http.StatusBadRequest)
		return
	}
	f.challengeMu.Lock()
	f.challenge, f.redirect = q.Get("code_challenge"), redirect.String()
	f.challengeMu.Unlock()
	complete := redirect.Query()
	complete.Set("code", enterpriseCode)
	complete.Set("state", q.Get("state"))
	redirect.RawQuery = complete.Encode()
	http.Redirect(w, r, redirect.String(), http.StatusFound)
}

// token verifies the actual verifier sent by the desktop. The deliberately
// short first grant makes the outgoing runtime publish a rotation in this run.
func (f *enterpriseFixture) token(w http.ResponseWriter, r *http.Request) {
	if err := r.ParseForm(); err != nil || r.Form.Get("client_id") != "aicodex-pigeon" || r.Form.Get("client_secret") != "" {
		f.t.Error("a public client must exchange by client id and PKCE without a client secret")
		http.Error(w, "invalid token request", http.StatusBadRequest)
		return
	}
	access, refresh, ttl := enterpriseAccess, enterpriseRenew, 3
	switch r.Form.Get("grant_type") {
	case "authorization_code":
		sum := sha256.Sum256([]byte(r.Form.Get("code_verifier")))
		f.challengeMu.Lock()
		matches := f.challenge == base64.RawURLEncoding.EncodeToString(sum[:]) && f.redirect == r.Form.Get("redirect_uri")
		f.challengeMu.Unlock()
		if !matches || r.Form.Get("code") != enterpriseCode || f.signed.Swap(true) {
			f.t.Error("incorrect or repeated code exchange")
			http.Error(w, "invalid grant", http.StatusBadRequest)
			return
		}
	case "refresh_token":
		if r.Form.Get("refresh_token") != enterpriseRenew || f.renewals.Add(1) != 1 {
			f.t.Error("refresh must use the current refresh token and rotate it only once")
			http.Error(w, "invalid refresh", http.StatusBadRequest)
			return
		}
		access, refresh, ttl = enterpriseAccess+"-rotated", enterpriseRenew+"-rotated", 3600
	default:
		f.t.Error("unexpected token grant")
		http.Error(w, "invalid grant", http.StatusBadRequest)
		return
	}
	f.write(w, map[string]any{"token_type": "Bearer", "access_token": access, "refresh_token": refresh, "expires_in": ttl, "scope": enterpriseScope})
}

func (f *enterpriseFixture) validBearer(w http.ResponseWriter, r *http.Request) bool {
	value := r.Header.Get("Authorization")
	if f.apiKey != "" && value == "Bearer "+f.apiKey {
		return true
	}
	expected := enterpriseAccess
	if f.renewals.Load() > 0 {
		expected += "-rotated"
	}
	if f.apiKey == "" && value == "Bearer "+expected {
		return true
	}
	f.t.Errorf("%s did not carry its designated enterprise credential", r.URL.Path)
	http.Error(w, "missing access token", http.StatusUnauthorized)
	return false
}

func (f *enterpriseFixture) responses(w http.ResponseWriter, r *http.Request) {
	if !f.validBearer(w, r) {
		return
	}
	var req struct {
		Model  string           `json:"model"`
		Stream bool             `json:"stream"`
		Input  []map[string]any `json:"input"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Model != enterpriseModel {
		f.t.Errorf("upstream Responses expected the remote model id")
		http.Error(w, "invalid Responses request", http.StatusBadRequest)
		return
	}
	f.turns.Add(1)
	if f.unavailable.Load() {
		http.Error(w, `{"error":{"message":"fixture unavailable"}}`, http.StatusServiceUnavailable)
		return
	}
	if !req.Stream {
		f.t.Error("a successful Responses turn must be streamed")
		http.Error(w, "invalid Responses request", http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	if strings.Contains(fmt.Sprint(req.Input), "fixture WorkBuddy chat") {
		_, _ = io.WriteString(w, `data: {"type":"response.output_text.delta","item_id":"msg_workbuddy","output_index":0,"content_index":0,"delta":"WorkBuddy answer from enterprise fixture"}`+"\n\n"+
			`data: {"type":"response.completed","response":{"id":"resp_workbuddy","object":"response","status":"completed","output":[],"usage":{"input_tokens":5,"output_tokens":2}}}`+"\n\n")
		return
	}
	item := `{"type":"function_call","id":"fc_fixture","call_id":"call_fixture","name":"read_fixture","arguments":"{}","status":"completed"}`
	responseID := "resp_fixture_tool"
	for _, input := range req.Input {
		if input["type"] == "function_call_output" && input["call_id"] == "call_fixture" && input["output"] == "fixture tool result" {
			responseID = "resp_fixture_text"
			item = `{"type":"message","role":"assistant","content":[{"type":"output_text","text":"second turn from enterprise fixture"}]}`
		}
	}
	// The same stream event sequence a Responses client consumes, with an
	// observable flush before the terminal frame.
	fmt.Fprintf(w, "data: {\"type\":\"response.created\",\"response\":{\"id\":%q,\"object\":\"response\",\"status\":\"in_progress\",\"output\":[]}}\n\n", responseID)
	if responseID == "resp_fixture_tool" {
		_, _ = io.WriteString(w, `data: {"type":"response.output_item.added","output_index":0,"item":{"type":"function_call","id":"fc_fixture","call_id":"call_fixture","name":"read_fixture","arguments":"","status":"in_progress"}}`+"\n\n"+
			`data: {"type":"response.function_call_arguments.delta","item_id":"fc_fixture","output_index":0,"delta":"{}"}`+"\n\n")
	} else {
		_, _ = io.WriteString(w, `data: {"type":"response.output_text.delta","item_id":"msg_fixture","output_index":0,"content_index":0,"delta":"second turn from enterprise fixture"}`+"\n\n")
	}
	fmt.Fprintf(w, "data: {\"type\":\"response.output_item.done\",\"output_index\":0,\"item\":%s}\n\n", item)
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
	fmt.Fprintf(w, "data: {\"type\":\"response.completed\",\"response\":{\"id\":%q,\"object\":\"response\",\"status\":\"completed\",\"output\":[%s]}}\n\n", responseID, item)
}

// enterpriseFixtureClient leaves both HTTPS service URLs and validation in
// place, dialing the locally trusted test certificate for the fixture name.
// It has no way to open an external connection even if a request is wrong.
func enterpriseFixtureClient(t *testing.T, upstream *httptest.Server) *http.Client {
	t.Helper()
	transport := upstream.Client().Transport.(*http.Transport).Clone()
	dialer := &net.Dialer{}
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address == "gateway.example.com:443" {
			address = upstream.Listener.Addr().String()
		} else if host, _, err := net.SplitHostPort(address); err != nil || host != "127.0.0.1" {
			return nil, fmt.Errorf("unexpected connection in fixture: %s", address)
		}
		return dialer.DialContext(ctx, network, address)
	}
	t.Cleanup(transport.CloseIdleConnections)
	return &http.Client{Timeout: 5 * time.Second, Transport: transport}
}

// enterpriseCall uses the actual HTTP servers to exercise the control and
// data planes with the same request form their UI and agent clients use.
func enterpriseCall(t *testing.T, client *http.Client, method, target, secret, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, target, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	result, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(result)
}

func enterpriseKey(t *testing.T, name string, models ...string) string {
	t.Helper()
	secret, err := access.Update("add-key", access.Change{Name: name})
	if err != nil {
		t.Fatal(err)
	}
	identity, err := access.Check(secret)
	if err != nil {
		t.Fatal(err)
	}
	if len(models) != 0 {
		if _, err := access.Update("models-key", access.Change{Key: identity.KeyID, Models: models}); err != nil {
			t.Fatal(err)
		}
	}
	return secret
}

// isolateEnterpriseAcceptance also constrains the application's incidental
// metadata reads, which run on clients outside the synthetic upstream.
func isolateEnterpriseAcceptance(t *testing.T) {
	t.Helper()
	sandboxHome(t)
	before := http.DefaultTransport
	transport := before.(*http.Transport).Clone()
	http.DefaultTransport = transport
	testenv.Offline()
	t.Cleanup(func() {
		transport.CloseIdleConnections()
		http.DefaultTransport = before
	})
}

// TestAICodexGatewayAcceptance drives the desktop JSON surface and real Front
// handler through a controlled identity and model service. It deliberately
// sets an otherwise allowed public fallback to catch cross-vendor traffic.
func TestAICodexGatewayAcceptance(t *testing.T) {
	isolateEnterpriseAcceptance(t)
	fixture := &enterpriseFixture{t: t}
	type discoveryFailure struct {
		name, body, diagnostic string
		status                 int
	}
	var discovery atomic.Pointer[discoveryFailure]
	upstream := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		failure := discovery.Load()
		if failure != nil && r.Method == http.MethodGet && r.URL.Path == enterpriseAPI+"/configuration" {
			if r.Header.Get("Authorization") != "" {
				t.Error("discovery sent an authorization header")
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(failure.status)
			_, _ = io.WriteString(w, failure.body)
			return
		}
		fixture.ServeHTTP(w, r)
	}))
	defer upstream.Close()
	up := enterpriseFixtureClient(t, upstream)
	t.Cleanup(provider.AICodexAuthForTest(up))
	t.Cleanup(provider.AICodexGatewayHTTPClientForTest(up))
	var publicTurns atomic.Int32
	public := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		publicTurns.Add(1)
		http.Error(w, "public fallback received enterprise traffic", http.StatusBadGateway)
	}))
	defer public.Close()
	chatGPT := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/backend-api/codex/models" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"models":[{"slug":"fixture-openai-model","display_name":"Fixture OpenAI model","visibility":"list","context_window":400000}]}`)
	}))
	defer chatGPT.Close()
	oldCodexBase := provider.CodexBase
	provider.CodexBase = chatGPT.URL + "/backend-api/codex"
	t.Cleanup(func() { provider.CodexBase = oldCodexBase })
	if err := provider.Save(provider.Provider{
		ID: "public-fixture", Name: "Fixture fallback", Key: "fixture-public-key",
		Responses: public.URL + "/v1", Models: []string{enterpriseModel},
	}); err != nil {
		t.Fatal(err)
	}
	publicRef := "public-fixture/" + enterpriseModel
	if err := settings.Save(settings.Settings{Fallback: []string{publicRef}}); err != nil {
		t.Fatal(err)
	}

	modelRef := provider.AICodexGatewayID + "/" + enterpriseModel
	key := enterpriseKey(t, "Explicit enterprise key", modelRef, publicRef)
	unrestricted := enterpriseKey(t, "Unrestricted key")
	local := httptest.NewServer(gateway.New().Front())
	defer local.Close()
	t.Setenv("PIGEON_ADDR", strings.TrimPrefix(local.URL, "http://"))
	windows := &importWindows{}
	gui := httptest.NewServer(Handler(windows, nil))
	defer gui.Close()
	// Saving a provider rewrites agent model files in the background. Finish
	// these writes while the test gateway and its temporary home still exist.
	defer agent.SyncCatalogSettled()
	client := &http.Client{Timeout: 15 * time.Second}
	const control = "/api/aicodex-gateway"
	post := func(path, value string) string {
		t.Helper()
		code, body := enterpriseCall(t, client, http.MethodPost, gui.URL+control+path, "", value)
		if code < 200 || code >= 300 {
			t.Fatalf("control %s: HTTP %d %s", path, code, body)
		}
		return body
	}

	const signInBody = `{"server":"` + enterpriseOrigin + `"}`
	for _, failure := range []discoveryFailure{
		{
			name: "route missing", status: http.StatusNotFound,
			body:       `{"error":{"message":"Invalid URL (GET /api/v2/auth/oidc/pigeon/configuration)","type":"invalid_request_error"}}`,
			diagnostic: "This server has no AICodex Gateway sign-in endpoint. Ask your gateway administrator to check the version and routing.",
		},
		{
			name: "client disabled", status: http.StatusServiceUnavailable,
			body:       `{"code":"pigeon_oidc_disabled","message":"internal gateway diagnostic"}`,
			diagnostic: "AICodex Gateway sign-in is disabled. Ask your gateway administrator to enable it.",
		},
		{
			name: "identity mismatch", status: http.StatusServiceUnavailable,
			body:       `{"code":"discovery_issuer_mismatch","message":"internal gateway diagnostic"}`,
			diagnostic: "AICodex Gateway sign-in configuration is unavailable. Ask your gateway administrator to check the identity center.",
		},
	} {
		t.Run(failure.name, func(t *testing.T) {
			discovery.Store(&failure)
			t.Cleanup(func() { discovery.Store(nil) })
			code, body := enterpriseCall(t, client, http.MethodPost, gui.URL+control+"/signin", "", signInBody)
			var result struct{ Error, ID, URL string }
			if err := json.Unmarshal([]byte(body), &result); err != nil ||
				code != http.StatusBadRequest || result.Error != failure.diagnostic || result.ID != "" || result.URL != "" {
				t.Fatalf("failed discovery returned HTTP %d %s, want an actionable diagnostic without a browser URL", code, body)
			}
			status := provider.GetAICodexGatewayStatus()
			if status.Server != enterpriseOrigin || status.CredentialPresent || status.Enabled || fixture.signed.Load() {
				t.Fatalf("failed discovery did not preserve an unsigned, disabled supplier for retry: %+v", status)
			}
		})
	}

	var sign provider.SignInState
	started := post("/signin", signInBody)
	if err := json.Unmarshal([]byte(started), &sign); err != nil || sign.ID == "" || sign.URL == "" {
		t.Fatalf("signin did not return a browser URL and attempt: %s", started)
	}
	if code, _ := enterpriseCall(t, up, http.MethodGet, sign.URL, "", ""); code != http.StatusOK {
		t.Fatalf("simulated browser callback: HTTP %d", code)
	}
	pollEnterprise(t, "completed sign-in", func() bool {
		code, body := enterpriseCall(t, client, http.MethodGet, gui.URL+control+"/signin/"+sign.ID, "", "")
		var got provider.SignInState
		return code == http.StatusOK && json.Unmarshal([]byte(body), &got) == nil && got.State == "done"
	})
	post("/refresh", "{}")
	post("/enable", `{"enabled":true}`)
	code, panel := enterpriseCall(t, client, http.MethodGet, gui.URL+"/api/providers", "", "")
	if code != http.StatusOK || !strings.Contains(panel, provider.AICodexGatewayID) ||
		strings.Contains(panel, enterpriseAccess) || strings.Contains(panel, enterpriseRenew) {
		t.Fatalf("provider panel did not expose an appropriate token-free status (HTTP %d)", code)
	}

	for _, secret := range []string{"", "fixture-unknown-local-token", unrestricted, key} {
		code, models := enterpriseCall(t, client, http.MethodGet, local.URL+"/v1/models", secret, "")
		if code != http.StatusOK || strings.Contains(models, modelRef) != (secret == key) ||
			strings.Contains(models, "fixture-unsupported") {
			t.Fatalf("unexpected catalog permissions (HTTP %d, explicitly bound=%v): %s", code, secret == key, models)
		}
	}
	first := `{"model":%q,"stream":true,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"fixture request"}]}],"tools":[{"type":"function","name":"read_fixture","parameters":{"type":"object","properties":{},"required":[]}}]}`
	ask := func(secret, body string) (int, string) {
		t.Helper()
		return enterpriseCall(t, client, http.MethodPost, local.URL+"/v1/responses", secret, body)
	}
	first = fmt.Sprintf(first, modelRef)
	denied := func(secret, body string) {
		t.Helper()
		before, other := fixture.turns.Load(), publicTurns.Load()
		code, _ := ask(secret, body)
		if (code != http.StatusUnauthorized && code != http.StatusForbidden && code != http.StatusNotFound) ||
			fixture.turns.Load() != before || publicTurns.Load() != other {
			t.Fatalf("request reached an upstream or succeeded after denial: HTTP %d, enterprise calls %d, fallback calls %d",
				code, fixture.turns.Load()-before, publicTurns.Load()-other)
		}
	}
	denied("", first)
	denied(unrestricted, first)
	denied(key, strings.Replace(first, enterpriseModel, "enterprise-hallucinated", 1))
	if code, body := ask(key, first); code != http.StatusOK || !strings.Contains(body, "call_fixture") ||
		!strings.Contains(body, "response.completed") {
		t.Fatalf("first Responses tool turn: HTTP %d %s", code, body)
	}
	pollEnterprise(t, "one refresh on a real model-catalog request", func() bool {
		post("/refresh", "{}")
		return fixture.renewals.Load() == 1
	})
	// A second client turn carries the previously returned tool call and its
	// result. Only the enterprise Responses implementation produces this text.
	second := fmt.Sprintf(`{"model":%q,"stream":true,"input":[
		{"type":"message","role":"user","content":[{"type":"input_text","text":"fixture request"}]},
		{"type":"function_call","id":"fc_fixture","call_id":"call_fixture","name":"read_fixture","arguments":"{}"},
		{"type":"function_call_output","call_id":"call_fixture","output":"fixture tool result"}]}`, modelRef)
	if code, body := ask(key, second); code != http.StatusOK || !strings.Contains(body, "second turn from enterprise fixture") {
		t.Fatalf("tool output turn: HTTP %d %s", code, body)
	}
	if !t.Run("WorkBuddy AI enterprise connection", func(t *testing.T) {
		verifyWorkBuddyEnterpriseConnection(t, client, gui.URL, local.URL, modelRef)
	}) {
		return
	}
	if !t.Run("Claude Code enterprise connection", func(t *testing.T) {
		verifyClaudeEnterpriseConnection(t, client, gui.URL, local.URL, modelRef)
	}) {
		return
	}
	if !t.Run("Codex enterprise profile", func(t *testing.T) {
		verifyCodexEnterpriseProfile(t, client, gui.URL, local.URL, modelRef)
	}) {
		return
	}

	fixture.noModels.Store(true)
	post("/refresh", "{}")
	if code, models := enterpriseCall(t, client, http.MethodGet, local.URL+"/v1/models", key, ""); code != http.StatusOK || strings.Contains(models, modelRef) {
		t.Fatalf("withdrawn model remained published: HTTP %d %s", code, models)
	}
	denied(key, first)
	fixture.noModels.Store(false)
	post("/refresh", "{}")

	fixture.unavailable.Store(true)
	beforeOutage := fixture.turns.Load()
	// Ask for a non-streaming failure so the response status itself carries
	// the vendor outage instead of an error frame in a live stream.
	if code, _ := ask(key, strings.Replace(first, `"stream":true`, `"stream":false`, 1)); code != http.StatusServiceUnavailable ||
		publicTurns.Load() != 0 || fixture.turns.Load() != beforeOutage+1 {
		t.Fatalf("enterprise outage did not stop at the upstream: HTTP %d, enterprise calls %d, fallback calls %d",
			code, fixture.turns.Load(), publicTurns.Load())
	}
	post("/enable", `{"enabled":false}`)
	denied(key, first)
	post("/signout", "{}")
	denied(key, first)
	if signedOut := provider.GetAICodexGatewayStatus(); !signedOut.Configured || signedOut.Server != enterpriseOrigin ||
		signedOut.CredentialPresent || signedOut.Enabled {
		t.Fatalf("sign-out must keep the configured gateway and clear its session: %+v", signedOut)
	}
	post("/remove", "{}")
	if removed := provider.GetAICodexGatewayStatus(); removed != (provider.AICodexGatewayStatus{}) {
		t.Fatalf("removal must clear the local gateway configuration: %+v", removed)
	}
	if fixture.renewals.Load() != 1 || publicTurns.Load() != 0 {
		t.Fatalf("expected one renewal and no fallback: turns=%d renewals=%d fallback=%d",
			fixture.turns.Load(), fixture.renewals.Load(), publicTurns.Load())
	}
}

func connectAcceptanceAgent(t *testing.T, client *http.Client, gui, owner, ref string) string {
	t.Helper()
	route := gui + "/api/agents/enterprise/" + owner
	code, choices := enterpriseCall(t, client, http.MethodGet, route, "", "")
	if code != http.StatusOK || !strings.Contains(choices, ref) || strings.Contains(choices, enterpriseAccess) || strings.Contains(choices, enterpriseRenew) {
		t.Fatalf("%s model selection did not expose the model without credentials (HTTP %d)", owner, code)
	}
	code, body := enterpriseCall(t, client, http.MethodPost, route, "", fmt.Sprintf(`{"models":[%q],"handoff":false}`, ref))
	var state struct {
		Connected *struct{ How string }
	}
	if err := json.Unmarshal([]byte(body), &state); err != nil || code != http.StatusOK || state.Connected == nil || state.Connected.How != "enterprise" {
		t.Fatalf("%s enterprise connection failed (HTTP %d)", owner, code)
	}
	key, err := access.AgentKey(owner)
	if err != nil || key.Secret == "" || !slices.Equal(key.Models, []string{ref}) || strings.Contains(body, key.Secret) ||
		strings.Contains(body, enterpriseAccess) || strings.Contains(body, enterpriseRenew) {
		t.Fatalf("%s connection did not issue a scoped local credential without disclosing it", owner)
	}
	return key.Secret
}

func acceptanceAgentConfig(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), enterpriseAccess) || strings.Contains(string(data), enterpriseRenew) {
		t.Fatal("upstream login credential was written into an Agent configuration")
	}
	return data
}

func writeAcceptanceAgentConfig(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func verifyClaudeEnterpriseConnection(t *testing.T, client *http.Client, gui, local, ref string) {
	t.Helper()
	dir := filepath.Join(os.Getenv("HOME"), ".claude")
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	path := filepath.Join(dir, "settings.json")
	writeAcceptanceAgentConfig(t, path, `{"model":"previous-default","env":{"EXISTING_PICK":"keep"}}`)
	secret := connectAcceptanceAgent(t, client, gui, "claude", ref)
	var config struct {
		Model string
		Env   map[string]string
	}
	if err := json.Unmarshal(acceptanceAgentConfig(t, path), &config); err != nil {
		t.Fatal(err)
	}
	base := config.Env["ANTHROPIC_BASE_URL"]
	if base != local+"/agent/claude" || config.Env["ANTHROPIC_AUTH_TOKEN"] != secret || config.Env["EXISTING_PICK"] != "keep" {
		t.Fatal("Claude Code did not receive its scoped endpoint and credential while keeping its existing environment")
	}
	first := fmt.Sprintf(`{"model":%q,"max_tokens":32,"messages":[{"role":"user","content":"fixture request"}],"tools":[{"name":"read_fixture","input_schema":{"type":"object","properties":{}}}]}`, ref)
	url := base + "/v1/messages"
	code, body := enterpriseCall(t, client, http.MethodPost, url, secret, first)
	var toolResponse struct {
		Content    []struct{ Type, ID, Name string }
		StopReason string `json:"stop_reason"`
	}
	if err := json.Unmarshal([]byte(body), &toolResponse); err != nil || code != http.StatusOK || toolResponse.StopReason != "tool_use" ||
		len(toolResponse.Content) != 1 || toolResponse.Content[0].ID == "" || toolResponse.Content[0].Name != "read_fixture" {
		t.Fatalf("Claude Messages request did not receive a translated tool call (HTTP %d): %s", code, body)
	}
	second := fmt.Sprintf(`{"model":%q,"stream":true,"max_tokens":32,"messages":[
		{"role":"user","content":"fixture request"},
		{"role":"assistant","content":[{"type":"tool_use","id":%q,"name":"read_fixture","input":{}}]},
		{"role":"user","content":[{"type":"tool_result","tool_use_id":%q,"content":"fixture tool result"}]}]}`, ref, toolResponse.Content[0].ID, toolResponse.Content[0].ID)
	if code, result := enterpriseCall(t, client, http.MethodPost, url, secret, second); code != http.StatusOK || !strings.Contains(result, "second turn from enterprise fixture") || !strings.Contains(result, "event: message_stop") {
		t.Fatalf("Claude Messages tool result did not reach the OIDC upstream (HTTP %d): %s", code, result)
	}
	if code, result := enterpriseCall(t, client, http.MethodPost, url+"/count_tokens", secret, first); code != http.StatusOK || !strings.Contains(result, `"input_tokens"`) {
		t.Fatalf("Claude Messages token estimation failed (HTTP %d): %s", code, result)
	}
	if code, _ := enterpriseCall(t, client, http.MethodPost, gui+"/api/agents/disconnect/claude", "", `{}`); code != http.StatusOK {
		t.Fatalf("Claude Code disconnect failed (HTTP %d)", code)
	}
	if code, _ := enterpriseCall(t, client, http.MethodPost, url, secret, first); code != http.StatusUnauthorized {
		t.Fatalf("Claude Code key was not revoked (HTTP %d)", code)
	}
	config.Env = nil
	if err := json.Unmarshal(acceptanceAgentConfig(t, path), &config); err != nil || config.Model != "previous-default" ||
		config.Env["EXISTING_PICK"] != "keep" || config.Env["ANTHROPIC_AUTH_TOKEN"] != "" {
		t.Fatal("Claude Code's settings were not restored on disconnect")
	}
}

func verifyCodexEnterpriseProfile(t *testing.T, client *http.Client, gui, local, ref string) {
	t.Helper()
	dir := filepath.Join(os.Getenv("HOME"), ".codex")
	t.Setenv("CODEX_HOME", dir)
	const originalConfig = "model = \"fixture-openai-model\"\n"
	const originalAuth = `{"auth_mode":"chatgpt","tokens":{"access_token":"fixture-chatgpt-access","account_id":"fixture-account"}}`
	mainConfig, authConfig := filepath.Join(dir, "config.toml"), filepath.Join(dir, "auth.json")
	writeAcceptanceAgentConfig(t, mainConfig, originalConfig)
	writeAcceptanceAgentConfig(t, authConfig, originalAuth)
	secret := connectAcceptanceAgent(t, client, gui, "codex", ref)
	profilePath := filepath.Join(dir, "pigeon-enterprise.config.toml")
	var profile struct {
		Model     string `toml:"model"`
		Providers map[string]struct {
			BaseURL    string `toml:"base_url"`
			Bearer     string `toml:"experimental_bearer_token"`
			OpenAIAuth bool   `toml:"requires_openai_auth"`
		} `toml:"model_providers"`
	}
	if err := toml.Unmarshal(acceptanceAgentConfig(t, profilePath), &profile); err != nil {
		t.Fatal(err)
	}
	p := profile.Providers["pigeon-enterprise"]
	if profile.Model != ref || p.BaseURL != local+"/agent/codex/v1" || p.Bearer != secret || p.OpenAIAuth {
		t.Fatal("Codex profile did not use its scoped endpoint and credential")
	}
	input := fmt.Sprintf(`{"model":%q,"stream":true,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"fixture request"}]}]}`, ref)
	if code, result := enterpriseCall(t, client, http.MethodPost, p.BaseURL+"/responses", secret, input); code != http.StatusOK || !strings.Contains(result, "response.completed") {
		t.Fatalf("Codex profile could not use the authorized Responses model (HTTP %d): %s", code, result)
	}
	if code, _ := enterpriseCall(t, client, http.MethodPost, gui+"/api/agents/enterprise/codex", "", `{"disconnect":true}`); code != http.StatusOK {
		t.Fatalf("Codex enterprise profile disconnect failed (HTTP %d)", code)
	}
	if code, _ := enterpriseCall(t, client, http.MethodPost, p.BaseURL+"/responses", secret, input); code != http.StatusUnauthorized {
		t.Fatalf("Codex key was not revoked (HTTP %d)", code)
	}
	if _, err := os.Stat(profilePath); !os.IsNotExist(err) {
		t.Fatalf("Codex enterprise profile survived disconnect: %v", err)
	}
	if string(acceptanceAgentConfig(t, mainConfig)) != originalConfig || string(acceptanceAgentConfig(t, authConfig)) != originalAuth {
		t.Fatal("Codex's ordinary configuration or ChatGPT credentials changed")
	}
}

func verifyWorkBuddyEnterpriseConnection(t *testing.T, client *http.Client, gui, local, ref string) {
	t.Helper()
	const route = "/api/agents/enterprise/workbuddy-ai"
	const own = "workbuddy-existing-custom-model"
	config := filepath.Join(os.Getenv("HOME"), ".workbuddy-ai", "models.json")
	if err := os.MkdirAll(filepath.Dir(config), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config, []byte(`[{"id":"`+own+`","vendor":"custom","url":"https://fixture.invalid/chat/completions"}]`), 0o600); err != nil {
		t.Fatal(err)
	}
	code, choices := enterpriseCall(t, client, http.MethodGet, gui+route, "", "")
	if code != http.StatusOK || !strings.Contains(choices, ref) || strings.Contains(choices, enterpriseAccess) || strings.Contains(choices, enterpriseRenew) {
		t.Fatalf("WorkBuddy model selection response was missing or exposed a credential (HTTP %d)", code)
	}
	code, connected := enterpriseCall(t, client, http.MethodPost, gui+route, "", fmt.Sprintf(`{"models":[%q],"handoff":false}`, ref))
	var state struct {
		Connected *struct{ How string }
	}
	if err := json.Unmarshal([]byte(connected), &state); err != nil || code != http.StatusOK || state.Connected == nil || state.Connected.How != "enterprise" {
		t.Fatalf("WorkBuddy enterprise connection failed (HTTP %d)", code)
	}
	raw, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	var models []struct{ ID, APIKey, URL string }
	if err := json.Unmarshal(raw, &models); err != nil {
		t.Fatal(err)
	}
	var key, endpoint string
	keptOwn := false
	for _, model := range models {
		if model.ID == ref {
			key, endpoint = model.APIKey, model.URL
		}
		keptOwn = keptOwn || model.ID == own
	}
	owner, identity, err := access.CheckAgentKey(key)
	exactGrant := slices.Equal(identity.Models, []string{ref})
	disclosedKey := key != "" && (strings.Contains(choices, key) || strings.Contains(connected, key))
	disclosedLogin := strings.Contains(string(raw), enterpriseAccess) || strings.Contains(string(raw), enterpriseRenew)
	if !keptOwn || endpoint != local+"/agent/workbuddy-ai/v1/chat/completions" || err != nil || owner != "workbuddy-ai" || identity.Default ||
		!exactGrant || disclosedKey || disclosedLogin {
		t.Fatalf("wrong WorkBuddy config: kept custom model=%t, endpoint=%q, owner=%q, key authenticated=%t, exact grant=%t, disclosed key=%t, disclosed login=%t",
			keptOwn, endpoint, owner, err == nil, exactGrant, disclosedKey, disclosedLogin)
	}
	chat := fmt.Sprintf(`{"model":%q,"stream":true,"messages":[{"role":"user","content":"fixture WorkBuddy chat"}]}`, ref)
	if code, result := enterpriseCall(t, client, http.MethodPost, endpoint, key, chat); code != http.StatusOK ||
		!strings.Contains(result, "chat.completion.chunk") || !strings.Contains(result, "WorkBuddy answer from enterprise fixture") {
		t.Fatalf("WorkBuddy-generated Chat configuration could not talk to the Responses-only model (HTTP %d): %s", code, result)
	}
}

// TestAICodexGatewayAPIKeyAcceptance covers the distinct pilot provider. It
// uses the normal provider save and discovery routes and shares the same
// local managed-key boundary without contacting the authorization service.
func TestAICodexGatewayAPIKeyAcceptance(t *testing.T) {
	isolateEnterpriseAcceptance(t)
	const enterpriseKeyValue = "fixture-administrator-issued-key"
	fixture := &enterpriseFixture{t: t, apiKey: enterpriseKeyValue}
	upstream := httptest.NewTLSServer(fixture)
	defer upstream.Close()
	up := enterpriseFixtureClient(t, upstream)
	t.Cleanup(provider.AICodexGatewayHTTPClientForTest(up))
	id := provider.AICodexGatewayKeyID
	ref := id + "/" + enterpriseModel
	key := enterpriseKey(t, "Pilot local key", ref)
	local := httptest.NewServer(gateway.New().Front())
	defer local.Close()
	t.Setenv("PIGEON_ADDR", strings.TrimPrefix(local.URL, "http://"))
	gui := httptest.NewServer(Handler(&importWindows{}, nil))
	defer gui.Close()
	defer agent.SyncCatalogSettled()
	client := &http.Client{Timeout: 5 * time.Second}
	save := fmt.Sprintf(`{"id":%q,"preset":%q,"key":%q,"responses":%q,"baseAPI":"responses","new":true}`,
		id, id, enterpriseKeyValue, enterpriseOrigin+"/v1")
	for _, action := range []struct{ name, payload string }{{"save", save}, {"models", fmt.Sprintf(`{"id":%q}`, id)}} {
		code, body := enterpriseCall(t, client, http.MethodPost, gui.URL+"/api/provider/"+action.name, "", action.payload)
		if code != http.StatusOK || strings.Contains(body, enterpriseKeyValue) {
			t.Fatalf("pilot %s: expected HTTP 200 without an exposed key, got %d", action.name, code)
		}
	}
	draft := fmt.Sprintf(`{"id":%q,"key":"unsaved-fixture-key","typed":true}`, id)
	if code, body := enterpriseCall(t, client, http.MethodPost, gui.URL+"/api/provider/models", "", draft); code != http.StatusBadRequest ||
		!strings.Contains(body, "before refreshing models") {
		t.Fatalf("pilot draft refresh: HTTP %d %s", code, body)
	}
	code, models := enterpriseCall(t, client, http.MethodGet, local.URL+"/v1/models", key, "")
	if code != http.StatusOK || !strings.Contains(models, ref) || strings.Contains(models, "fixture-unsupported") {
		t.Fatalf("pilot discovery: HTTP %d %s", code, models)
	}
	input := fmt.Sprintf(`{"model":%q,"stream":true,"input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"fixture pilot"}]}]}`, ref)
	if code, _ := enterpriseCall(t, client, http.MethodPost, local.URL+"/v1/responses", "", input); code < 400 {
		t.Fatalf("pilot inference without a local key: HTTP %d", code)
	}
	if code, body := enterpriseCall(t, client, http.MethodPost, local.URL+"/v1/responses", key, input); code != http.StatusOK ||
		!strings.Contains(body, "call_fixture") || fixture.turns.Load() != 1 || fixture.signed.Load() {
		t.Fatalf("pilot inference: HTTP %d, upstream calls %d: %s", code, fixture.turns.Load(), body)
	}
}

// pollEnterprise waits for the state the next request needs. A timeout is a
// failure instead of a successful sleep on a loaded runner.
func pollEnterprise(t *testing.T, state string, ready func() bool) {
	t.Helper()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	timer := time.NewTimer(10 * time.Second)
	defer timer.Stop()
	for {
		if ready() {
			return
		}
		select {
		case <-tick.C:
		case <-timer.C:
			t.Fatalf("waiting for %s", state)
		}
	}
}
