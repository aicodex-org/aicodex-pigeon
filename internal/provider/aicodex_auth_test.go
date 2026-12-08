package provider

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	testAICodexServer = "https://gateway.example.test/work"
	testAICodexIssuer = "https://identity.example.test"
)

type aicodexFixtureTransport func(*http.Request) (*http.Response, error)

func (f aicodexFixtureTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func aicodexFixtureConfig() aicodexOAuthConfig {
	return aicodexOAuthConfig{
		Issuer: testAICodexIssuer, Authorize: testAICodexIssuer + "/authorize", Token: testAICodexIssuer + "/token",
		ClientID: aicodexClientID, Scope: "openid profile offline_access aicodex.gateway", Resource: aicodexAudience,
	}
}

func aicodexFixtureReply(code int, body string) (*http.Response, error) {
	return &http.Response{StatusCode: code, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
}

func aicodexFixtureCredential() *aicodexCredential {
	return &aicodexCredential{
		Server: testAICodexServer, Config: aicodexFixtureConfig(), Generation: "known-generation",
		Principal: aicodexPrincipal{Subject: "known-subject", DisplayName: "Example"},
		Access:    "expired-access", Refresh: "original-refresh",
	}
}

type aicodexFaultStore struct {
	aicodexMemoryStore
	loadErr, saveErr error
}

func (s *aicodexFaultStore) load() (*aicodexCredential, error) {
	if s.loadErr != nil {
		return nil, s.loadErr
	}
	return s.aicodexMemoryStore.load()
}

func (s *aicodexFaultStore) save(c *aicodexCredential) error {
	if s.saveErr != nil {
		return s.saveErr
	}
	return s.aicodexMemoryStore.save(c)
}

type aicodexPendingSave struct {
	aicodexMemoryStore
	saving  chan struct{}
	release chan struct{}
}

func (s *aicodexPendingSave) save(c *aicodexCredential) error {
	close(s.saving)
	<-s.release
	return s.aicodexMemoryStore.save(c)
}

func aicodexFixtureLogin(a *aicodexAuthManager) *aicodexLogin {
	ctx, cancel := context.WithCancel(context.Background())
	redirect, _ := url.Parse("http://127.0.0.1:12345" + aicodexCallbackPath)
	login := &aicodexLogin{
		epoch: a.beginLogin(), ctx: ctx, cancel: cancel, server: testAICodexServer,
		config: aicodexFixtureConfig(), redirect: redirect, state: "known-state", verifier: "known-verifier",
		status: SignInState{ID: "browser-flow", State: "waiting"},
	}
	a.login = login
	return login
}

func TestAICodexAuthorizationBindsRedirectStateNonceAndPKCE(t *testing.T) {
	c := aicodexFixtureConfig()
	got, err := url.Parse(c.authorizationURL("http://127.0.0.1:12345"+aicodexCallbackPath, "state", "nonce", "verifier"))
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte("verifier"))
	expected := map[string]string{
		"redirect_uri": "http://127.0.0.1:12345" + aicodexCallbackPath, "state": "state", "nonce": "nonce",
		"client_id": aicodexClientID, "resource": aicodexAudience, "code_challenge_method": "S256",
		"code_challenge": base64.RawURLEncoding.EncodeToString(digest[:]),
	}
	for key, value := range expected {
		if got.Query().Get(key) != value {
			t.Errorf("%s = %q, want %q", key, got.Query().Get(key), value)
		}
	}
	c.Token = "https://foreign.example.test/token"
	if c.validated() == nil {
		t.Error("configuration accepted a code exchange outside the issuer")
	}
	for _, scope := range []string{
		"openid offline_access aicodex.gateway",
		"openid profile email offline_access aicodex.gateway",
		"openid profile profile aicodex.gateway",
	} {
		c = aicodexFixtureConfig()
		c.Scope = scope
		if c.validated() == nil {
			t.Errorf("configuration accepted scope %q", scope)
		}
	}
}

func TestAICodexDiscoveryErrorsExplainGatewayReadiness(t *testing.T) {
	for _, test := range []struct {
		name   string
		status int
		body   string
		want   string
	}{
		{"missing route", 404, `{"error":{"message":"Invalid URL"}}`, "This server has no AICodex Gateway sign-in endpoint. Ask your gateway administrator to check the version and routing."},
		{"disabled", 503, `{"code":"pigeon_oidc_disabled","message":"private detail"}`, "AICodex Gateway sign-in is disabled. Ask your gateway administrator to enable it."},
		{"unavailable", 503, `{"code":"discovery_unavailable","message":"private detail"}`, "AICodex Gateway sign-in configuration is unavailable. Ask your gateway administrator to check the identity center."},
		{"other status", 500, `{"message":"private detail"}`, "AICodex gateway identity configuration failed (HTTP 500)"},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := &http.Client{Transport: aicodexFixtureTransport(func(r *http.Request) (*http.Response, error) {
				if r.Method != http.MethodGet || r.URL.String() != testAICodexServer+aicodexOIDCRoot+"/configuration" || r.Header.Get("Authorization") != "" {
					t.Errorf("unexpected discovery request: %s %s", r.Method, r.URL)
				}
				return aicodexFixtureReply(test.status, test.body)
			})}
			manager := newAICodexAuthManager(&aicodexMemoryStore{}, client, nil)
			if _, err := manager.discover(context.Background(), testAICodexServer); err == nil || err.Error() != test.want {
				t.Errorf("discovery error = %v, want %q", err, test.want)
			}
		})
	}
}

func TestAICodexDoesNotPublishSignInAfterGatewayChanges(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	configured := true
	a := newAICodexAuthManager(&aicodexMemoryStore{}, nil, nil)
	a.configured = func(string) bool { return configured }
	epoch := a.beginLogin()
	configured = false
	got, err := a.startFlow(testAICodexServer, aicodexFixtureConfig(), listener, epoch, "")
	if !errors.Is(err, errSignInOver) || got.URL != "" {
		t.Fatalf("obsolete configuration published an authorization URL: %v", err)
	}
}

func TestAICodexGatewayChangeWaitsForSignInCommit(t *testing.T) {
	isolate(t)
	t.Cleanup(AICodexAuthForTest(&http.Client{}))
	a := aicodexAuth
	store := &aicodexPendingSave{saving: make(chan struct{}), release: make(chan struct{})}
	a.store = store
	if err := ConfigureAICodexGateway(testAICodexServer); err != nil {
		t.Fatal(err)
	}
	if _, err := a.current(); !errors.Is(err, ErrAICodexLoginRequired) {
		t.Fatalf("expected an unsigned gateway before the callback, got %v", err)
	}
	flow := aicodexFixtureLogin(a)
	defer flow.cancel()
	release := sync.OnceFunc(func() { close(store.release) })
	defer release()
	saved := make(chan error, 1)
	go func() { saved <- a.persistSignIn(flow, aicodexFixtureCredential()) }()
	select {
	case <-store.saving:
	case err := <-saved:
		t.Fatalf("callback ended before storing its credential: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("callback did not reach the secure store")
	}

	// While the secure store is writing, the credential is not yet visible
	// to a configuration edit. At this barrier the callback must own the
	// edit lock, regardless of when the concurrent edit gets scheduled.
	if aicodexProfileMu.TryLock() {
		aicodexProfileMu.Unlock()
		t.Error("gateway was editable before the sign-in credential became visible")
	}
	changed := make(chan error, 1)
	go func() { changed <- ConfigureAICodexGateway("https://another-gateway.example.test") }()
	release()
	saveErr, changeErr := <-saved, <-changed
	if saveErr != nil {
		t.Fatal(saveErr)
	}
	if changeErr == nil || !strings.Contains(changeErr.Error(), "sign out") {
		t.Fatalf("change after successful sign-in should require sign-out: %v", changeErr)
	}
	p, err := activeAICodexProfile()
	if err != nil || p.AICodexServer != testAICodexServer {
		t.Fatalf("configured server changed to %q with live credentials: %v", p.AICodexServer, err)
	}
}

func TestAICodexCanceledRequestDoesNotReplaceSignIn(t *testing.T) {
	client := &http.Client{Transport: aicodexFixtureTransport(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("unexpected discovery during a canceled request")
	})}
	a := newAICodexAuthManager(&aicodexMemoryStore{}, client, nil)
	live := aicodexFixtureLogin(a)
	defer live.cancel()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := a.startBroker(ctx, testAICodexServer); !errors.Is(err, context.Canceled) {
		t.Fatalf("native request returned %v", err)
	}
	if st, ok := a.status(live.status.ID); !ok || st.State != "waiting" {
		t.Fatal("an already-canceled native request interrupted the active sign-in")
	}
	if _, err := a.start(ctx, testAICodexServer); !errors.Is(err, context.Canceled) {
		t.Fatalf("browser request returned %v", err)
	}
	if st, ok := a.status(live.status.ID); !ok || st.State != "waiting" {
		t.Fatal("an already-canceled browser request interrupted the active sign-in")
	}
}

func TestAICodexCancellationWhileCheckingConfigurationKeepsCurrentAttempt(t *testing.T) {
	a := newAICodexAuthManager(&aicodexMemoryStore{}, &http.Client{}, nil)
	live := aicodexFixtureLogin(a)
	defer live.cancel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a.configured = func(string) bool {
		cancel()
		return true
	}
	if _, err := a.startBroker(ctx, testAICodexServer); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled request returned %v", err)
	}
	if st, ok := a.status(live.status.ID); !ok || st.State != "waiting" {
		t.Fatal("canceling during configuration interrupted the active sign-in")
	}
}

func TestAICodexCallbackRejectsWrongStateAndReplays(t *testing.T) {
	var exchanges int
	client := &http.Client{Transport: aicodexFixtureTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.String() {
		case aicodexFixtureConfig().Token:
			exchanges++
			if err := r.ParseForm(); err != nil ||
				r.Form.Get("code") != "browser-code" || r.Form.Get("code_verifier") != "known-verifier" ||
				r.Form.Get("redirect_uri") != "http://127.0.0.1:12345"+aicodexCallbackPath ||
				r.Form.Get("client_id") != aicodexClientID || r.Form.Get("resource") != aicodexAudience {
				t.Error("code exchange did not preserve PKCE bindings")
			}
			return aicodexFixtureReply(http.StatusOK, `{"access_token":"fresh-access","refresh_token":"rotation","token_type":"Bearer","expires_in":120}`)
		case testAICodexServer + aicodexOIDCRoot + "/bootstrap":
			if r.Header.Get("Authorization") != "Bearer fresh-access" {
				t.Error("bootstrap did not receive the access token")
			}
			return aicodexFixtureReply(http.StatusOK, `{"subject":"known-subject","display_name":"Example"}`)
		default:
			t.Errorf("unexpected target %s", r.URL)
			return aicodexFixtureReply(http.StatusBadRequest, "{}")
		}
	})}
	store := &aicodexMemoryStore{}
	a := newAICodexAuthManager(store, client, nil)
	login := aicodexFixtureLogin(a)
	t.Cleanup(login.cancel)
	for _, attempt := range []struct {
		query string
		want  int
	}{
		{"state=wrong&code=browser-code", http.StatusBadRequest},
		{"state=known-state&state=known-state&code=browser-code", http.StatusBadRequest},
		{"state=known-state&code=browser-code&code=browser-code", http.StatusBadRequest},
		{"state=known-state&code=browser-code", http.StatusOK},
		{"state=known-state&code=browser-code", http.StatusBadRequest},
	} {
		r := httptest.NewRequest(http.MethodGet, login.redirect.String()+"?"+attempt.query, nil)
		w := httptest.NewRecorder()
		a.callback(login, w, r)
		if got := w.Result().StatusCode; got != attempt.want {
			t.Fatalf("callback %q returned status %d, want %d", attempt.query, got, attempt.want)
		}
	}
	got, err := store.load()
	if exchanges != 1 || err != nil || got == nil || got.Principal.Subject != "known-subject" {
		t.Fatalf("callback exchanged %d times or failed to bind the account", exchanges)
	}
}

func TestAICodexRefreshSharesRotationAndKeepsGeneration(t *testing.T) {
	var exchanges atomic.Int32
	entered, release := make(chan struct{}), make(chan struct{})
	client := &http.Client{Transport: aicodexFixtureTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/token":
			if exchanges.Add(1) == 1 {
				close(entered)
				<-release
			}
			if err := r.ParseForm(); err != nil || r.Form.Get("refresh_token") != "original-refresh" {
				t.Error("refresh did not use the current credential")
			}
			return aicodexFixtureReply(http.StatusOK, `{"access_token":"new-access","refresh_token":"rotated-refresh","token_type":"Bearer","expires_in":3600}`)
		default:
			return aicodexFixtureReply(http.StatusOK, `{"subject":"known-subject"}`)
		}
	})}
	store := &aicodexMemoryStore{credential: aicodexFixtureCredential()}
	a := newAICodexAuthManager(store, client, nil)
	var calls sync.WaitGroup
	for range 6 {
		calls.Go(func() {
			got, err := a.bearer(context.Background(), testAICodexServer, "known-generation")
			if got != "new-access" || err != nil {
				t.Errorf("bearer: expected rotated token, got %v", err)
			}
		})
	}
	<-entered
	close(release)
	calls.Wait()
	saved, _ := store.load()
	if exchanges.Load() != 1 || saved.Refresh != "rotated-refresh" || saved.Generation != "known-generation" || saved.NeedsVerify {
		t.Fatal("refresh rotation was not coalesced and published")
	}
	if _, err := a.bearer(context.Background(), testAICodexServer, "old-generation"); !errors.Is(err, ErrAICodexLoginRequired) {
		t.Fatalf("stale account generation: %v", err)
	}
}

func TestAICodexRefreshCanResumeVerifiedIdentityAfterOutage(t *testing.T) {
	var verify, exchanges atomic.Int32
	client := &http.Client{Transport: aicodexFixtureTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/token" {
			exchanges.Add(1)
			return aicodexFixtureReply(http.StatusOK, `{"access_token":"new-access","refresh_token":"rotated-refresh","token_type":"Bearer","expires_in":120}`)
		}
		if verify.Add(1) == 1 {
			return aicodexFixtureReply(http.StatusServiceUnavailable, `{"error":"outage"}`)
		}
		return aicodexFixtureReply(http.StatusOK, `{"subject":"known-subject"}`)
	})}
	store := &aicodexMemoryStore{credential: aicodexFixtureCredential()}
	a := newAICodexAuthManager(store, client, nil)
	if got, err := a.bearer(context.Background(), testAICodexServer, "known-generation"); got != "" || err == nil {
		t.Fatal("sent a token while verification was unavailable")
	}
	saved, _ := store.load()
	if saved.Refresh != "rotated-refresh" || !saved.NeedsVerify {
		t.Fatal("lost the rotation instead of saving it pending verification")
	}
	restarted := newAICodexAuthManager(store, client, nil)
	if got, err := restarted.bearer(context.Background(), testAICodexServer, "known-generation"); got != "new-access" || err != nil {
		t.Fatalf("could not recover the verified token: %v", err)
	}
	if exchanges.Load() != 1 {
		t.Fatal("retry repeated a rotation that had already succeeded")
	}
}

func TestAICodexLogoutDropsRefreshInFlight(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	client := &http.Client{Transport: aicodexFixtureTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/token" {
			close(entered)
			<-release
			return aicodexFixtureReply(http.StatusOK, `{"access_token":"late-access","refresh_token":"late-rotation","token_type":"Bearer","expires_in":120}`)
		}
		return aicodexFixtureReply(http.StatusOK, `{"subject":"known-subject"}`)
	})}
	store := &aicodexMemoryStore{credential: aicodexFixtureCredential()}
	a := newAICodexAuthManager(store, client, nil)
	result := make(chan error, 1)
	go func() {
		_, err := a.bearer(context.Background(), testAICodexServer, "known-generation")
		result <- err
	}()
	<-entered
	err := a.signOut()
	close(release)
	if err != nil {
		t.Fatal(err)
	}
	if err := <-result; !errors.Is(err, ErrAICodexLoginRequired) {
		t.Fatalf("pending refresh survived logout: %v", err)
	}
	if c, err := store.load(); c != nil || err != nil {
		t.Fatal("logout restored a credential from a stale refresh")
	}
}

func TestAICodexCallbackNeverFollowsTokenRedirect(t *testing.T) {
	var calls atomic.Int32
	client := &http.Client{Transport: aicodexFixtureTransport(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		if r.URL.Host != "identity.example.test" {
			t.Error("followed a token-bearing request to a foreign origin")
		}
		return &http.Response{StatusCode: http.StatusTemporaryRedirect, Body: http.NoBody,
			Header: http.Header{"Location": {"https://foreign.example.test/token"}}}, nil
	})}
	a := newAICodexAuthManager(&aicodexMemoryStore{}, client, nil)
	_, err := a.token(context.Background(), aicodexFixtureConfig(), url.Values{"code_verifier": {"test-credential"}})
	if err == nil || strings.Contains(err.Error(), "test-credential") || calls.Load() != 1 {
		t.Fatalf("did not protect exchange: calls=%d, err=%v", calls.Load(), err)
	}
}

func TestAICodexRefreshRejectsChangedAccount(t *testing.T) {
	client := &http.Client{Transport: aicodexFixtureTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/token" {
			return aicodexFixtureReply(http.StatusOK, `{"access_token":"new-access","refresh_token":"rotated-refresh","token_type":"Bearer","expires_in":120}`)
		}
		return aicodexFixtureReply(http.StatusOK, `{"subject":"different-subject"}`)
	})}
	store := &aicodexMemoryStore{credential: aicodexFixtureCredential()}
	a := newAICodexAuthManager(store, client, nil)
	got, err := a.bearer(context.Background(), testAICodexServer, "known-generation")
	if got != "" || !errors.Is(err, ErrAICodexLoginRequired) {
		t.Fatalf("refresh unexpectedly changed accounts: %v", err)
	}
	if saved, _ := store.load(); saved != nil {
		t.Fatal("the changed account is still present in the local credential store")
	}
}

func TestAICodexCancelDuringCallbackNeverPersists(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	client := &http.Client{Transport: aicodexFixtureTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/token" {
			close(entered)
			<-release
			return aicodexFixtureReply(http.StatusOK, `{"access_token":"new-access","refresh_token":"rotated-refresh","token_type":"Bearer","expires_in":120}`)
		}
		return aicodexFixtureReply(http.StatusOK, `{"subject":"known-subject"}`)
	})}
	// A re-login must leave the previous login in place when canceled.
	initial := aicodexFixtureCredential()
	store := &aicodexMemoryStore{credential: initial}
	a := newAICodexAuthManager(store, client, nil)
	login := aicodexFixtureLogin(a)
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		request := httptest.NewRequest(http.MethodGet, login.redirect.String()+"?state=known-state&code=browser-code", nil)
		a.callback(login, httptest.NewRecorder(), request)
	}()
	<-entered
	a.endLogin(login.status.ID, "canceled", "")
	close(release)
	<-finished
	if status, _ := a.status(login.status.ID); status.State != "canceled" {
		t.Fatalf("callback changed the completed cancellation: %s", status.State)
	}
	if saved, _ := store.load(); saved != initial {
		t.Fatal("a canceled sign-in replaced the current local credential")
	}
}

func TestAICodexSharedProfileRotationAndLogout(t *testing.T) {
	var exchanges atomic.Int32
	client := &http.Client{Transport: aicodexFixtureTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/token" {
			exchanges.Add(1)
			return aicodexFixtureReply(http.StatusOK, `{"access_token":"new-access","refresh_token":"rotated-refresh","token_type":"Bearer","expires_in":120}`)
		}
		return aicodexFixtureReply(http.StatusOK, `{"subject":"known-subject"}`)
	})}
	initial := aicodexFixtureCredential()
	store := &aicodexMemoryStore{credential: initial}
	dir := t.TempDir()
	disk := &aicodexAuthProcess{dir: func() string { return dir }}
	if err := disk.change(initial.Generation); err != nil {
		t.Fatal(err)
	}
	first := newAICodexAuthManager(store, client, nil)
	second := newAICodexAuthManager(store, client, nil)
	first.process, second.process = disk, disk
	// Both processes have the old refresh token cached before one rotates.
	for _, manager := range []*aicodexAuthManager{first, second} {
		if _, err := manager.current(); err != nil {
			t.Fatal(err)
		}
	}

	var calls sync.WaitGroup
	for _, manager := range []*aicodexAuthManager{first, second} {
		calls.Go(func() {
			token, err := manager.bearer(context.Background(), testAICodexServer, initial.Generation)
			if err != nil || token != "new-access" {
				t.Errorf("shared profile failed to see the same rotation: %v", err)
			}
		})
	}
	calls.Wait()
	if exchanges.Load() != 1 {
		t.Fatalf("two processes spent the same refresh token %d times", exchanges.Load())
	}
	if err := first.signOut(); err != nil {
		t.Fatal(err)
	}
	if token, err := second.bearer(context.Background(), testAICodexServer, initial.Generation); token != "" || !errors.Is(err, ErrAICodexLoginRequired) {
		t.Fatal("another process kept its cached access token after logout")
	}
}

func TestAICodexCredentialRecoversAfterStoreUnlock(t *testing.T) {
	initial := aicodexFixtureCredential()
	locked := errors.New("fixture credential store is locked")
	store := &aicodexFaultStore{aicodexMemoryStore: aicodexMemoryStore{credential: initial}, loadErr: locked}
	a := newAICodexAuthManager(store, nil, nil)
	if _, err := a.current(); !errors.Is(err, locked) {
		t.Fatalf("initial credential error: %v", err)
	}
	store.loadErr = nil
	if _, err := a.current(); !errors.Is(err, locked) {
		t.Fatalf("credential read ignored the retry delay: %v", err)
	}
	a.retryAfter = time.Now().Add(-time.Second)
	if got, err := a.current(); err != nil || got != initial {
		t.Fatalf("credential did not recover after the store unlocked: %v", err)
	}
}

func TestAICodexFailedReloginKeepsTheStoredSession(t *testing.T) {
	initial := aicodexFixtureCredential()
	refused := errors.New("fixture credential store refused a new session")
	store := &aicodexFaultStore{aicodexMemoryStore: aicodexMemoryStore{credential: initial}, saveErr: refused}
	client := &http.Client{Transport: aicodexFixtureTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/token" {
			return aicodexFixtureReply(http.StatusOK, `{"access_token":"new-access","refresh_token":"new-refresh","token_type":"Bearer","expires_in":120}`)
		}
		return aicodexFixtureReply(http.StatusOK, `{"subject":"known-subject"}`)
	})}
	dir := t.TempDir()
	disk := &aicodexAuthProcess{dir: func() string { return dir }}
	if err := disk.change(initial.Generation); err != nil {
		t.Fatal(err)
	}
	a := newAICodexAuthManager(store, client, nil)
	a.process = disk
	flow := aicodexFixtureLogin(a)
	t.Cleanup(flow.cancel)
	flow.revision = initial.Generation
	if err := a.exchange(flow, "browser-code"); !errors.Is(err, refused) {
		t.Fatalf("re-login error: %v", err)
	}
	peer := newAICodexAuthManager(store, nil, nil)
	peer.process = disk
	if got, err := peer.current(); err != nil || got != initial {
		t.Fatalf("failed re-login invalidated the still-stored session: %v", err)
	}
}

func TestAICodexSignOutPreservesAnotherProcessNewSignIn(t *testing.T) {
	initial := aicodexFixtureCredential()
	store := &aicodexMemoryStore{credential: initial}
	dir := t.TempDir()
	disk := &aicodexAuthProcess{dir: func() string { return dir }}
	if err := disk.change(initial.Generation); err != nil {
		t.Fatal(err)
	}
	a := newAICodexAuthManager(store, nil, nil)
	a.process = disk
	release, err := disk.lock()
	if err != nil {
		t.Fatal(err)
	}
	locked := true
	defer func() {
		if locked {
			release()
		}
	}()
	done := make(chan error, 1)
	go func() { done <- a.signOut() }()
	deadline := time.Now().Add(2 * time.Second)
	for {
		a.mu.Lock()
		signingOut := a.signingOut > 0
		a.mu.Unlock()
		if signingOut {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("sign-out did not reach the shared credential lock")
		}
		time.Sleep(time.Millisecond)
	}
	next := *initial
	next.Generation, next.Access = "next-generation", "new-access"
	if err := disk.change(next.Generation); err != nil {
		t.Fatal(err)
	}
	if err := store.save(&next); err != nil {
		t.Fatal(err)
	}
	release()
	locked = false
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got, err := a.current(); err != nil || got != &next {
		t.Fatalf("the new shared sign-in was lost: %v", err)
	}
}

func TestAICodexRefreshAfterExpiryRejectsOnlyThatBearer(t *testing.T) {
	var exchanges atomic.Int32
	client := &http.Client{Transport: aicodexFixtureTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/token" {
			exchanges.Add(1)
			return aicodexFixtureReply(http.StatusOK, `{"access_token":"new-access","refresh_token":"rotated-refresh","token_type":"Bearer","expires_in":120}`)
		}
		return aicodexFixtureReply(http.StatusOK, `{"subject":"known-subject"}`)
	})}
	initial := aicodexFixtureCredential()
	initial.apply(aicodexOAuthTokens{Access: "old-access", ExpiresIn: 3600})
	store := &aicodexMemoryStore{credential: initial}
	a := newAICodexAuthManager(store, client, nil)
	for range 2 {
		got, err := a.bearerRejecting(context.Background(), testAICodexServer, initial.Generation, "old-access")
		if got != "new-access" || err != nil {
			t.Fatalf("could not recover the rejected token: %v", err)
		}
	}
	if exchanges.Load() != 1 {
		t.Fatal("rejected old access token refreshed the new bearer a second time")
	}
}
