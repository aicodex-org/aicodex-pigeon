package provider

import (
	"context"
	"crypto/subtle"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/yetone/magpie/internal/signinpage"
)

// ErrAICodexLoginRequired marks a missing or no longer valid enterprise
// sign-in. Network and keychain failures have separate error paths.
var ErrAICodexLoginRequired = errors.New("AICodex gateway sign-in is required")

const aicodexCredentialRetry = 5 * time.Second

type aicodexCredential struct {
	Server       string
	Config       aicodexOAuthConfig
	Desktop      *aicodexDesktopBroker `json:",omitempty"`
	Principal    aicodexPrincipal
	Generation   string
	Access       string
	Refresh      string
	Expires      time.Time
	RefreshAfter time.Time
	NeedsVerify  bool
}

type aicodexCredentialStore interface {
	load() (*aicodexCredential, error)
	save(*aicodexCredential) error
	remove() error
}

type aicodexAuthManager struct {
	// write serializes mutations to the secure store with sign-in
	// cancellation and logout. mu protects state read by requests and
	// status polling, and is never held over network or keychain calls.
	write sync.Mutex
	mu    sync.Mutex

	credential *aicodexCredential
	revision   string
	signingOut int
	loaded     bool
	loadErr    error
	retryAfter time.Time
	epoch      uint64
	login      *aicodexLogin
	refresh    *aicodexRefresh
	store      aicodexCredentialStore
	client     *http.Client
	onChanged  func()
	configured func(string) bool
	process    *aicodexAuthProcess
}

type aicodexLogin struct {
	epoch     uint64
	revision  string
	status    SignInState
	ctx       context.Context
	cancel    context.CancelFunc
	server    string
	config    aicodexOAuthConfig
	redirect  *url.URL
	state     string
	verifier  string
	broker    bool
	exchanged bool
}

type aicodexRefresh struct {
	done     chan struct{}
	cancel   context.CancelFunc
	rejected string
	err      error
}

var aicodexAuth *aicodexAuthManager

func init() {
	aicodexAuth = systemAICodexAuthManager()
}

func newAICodexAuthManager(store aicodexCredentialStore, client *http.Client, changed func()) *aicodexAuthManager {
	// A gateway and its configured issuer expose fixed endpoints. Keep
	// redirects out of both the credential and signed assertion paths.
	if client == nil {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.Proxy = nil
		transport.DialContext = aicodexGatewayDial
		client = &http.Client{Transport: transport}
	}
	pinned := *client
	pinned.Timeout = aicodexHTTPTimeout
	pinned.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &aicodexAuthManager{store: store, client: &pinned, onChanged: changed}
}

// StartAICodexSignIn opens a loopback callback and returns the authorization
// URL for the caller to open. The request context only bounds discovery.
func StartAICodexSignIn(ctx context.Context, server string) (SignInState, error) {
	return aicodexAuth.start(ctx, server)
}

// AICodexBrokerAttempt owns a native authorization window until Context ends.
type AICodexBrokerAttempt struct {
	SignInState
	CallbackURL string
	Context     context.Context
	manager     *aicodexAuthManager
}

// StartAICodexBrokerSignIn prepares the gateway's existing desktop flow. The
// desktop must intercept the returned HTTPS callback in an isolated window.
func StartAICodexBrokerSignIn(ctx context.Context, server string) (AICodexBrokerAttempt, error) {
	return aicodexAuth.startBroker(ctx, server)
}

// Complete receives the native window's callback outside the page API.
func (a AICodexBrokerAttempt) Complete(callback string) {
	a.manager.brokerCallback(a.ID, callback)
}

// Fail reports a native window startup failure to the waiting sign-in card.
func (a AICodexBrokerAttempt) Fail(message string) {
	a.manager.endLogin(a.ID, "failed", message)
}

// Cancel stops this attempt when the user closes the authorization window.
func (a AICodexBrokerAttempt) Cancel() {
	a.manager.endLogin(a.ID, "canceled", "")
}

// AICodexSignInStatus reads the current browser flow. Its result never
// contains the code, client-side verifier or returned credentials.
func AICodexSignInStatus(id string) (SignInState, bool) {
	return aicodexAuth.status(id)
}

// CancelAICodexSignIn stops a waiting flow. An already committed sign-in
// remains signed in and can be cleared with AICodexSignOut.
func CancelAICodexSignIn(id string) {
	aicodexAuth.endLogin(id, "canceled", "")
}

// AICodexSignOut clears the local session and its persistent credential.
func AICodexSignOut() error {
	return aicodexAuth.signOut()
}

func aicodexCredentialStatus() (server, subject, displayName, generation string, ok bool) {
	c, err := aicodexAuth.current()
	if err != nil {
		return "", "", "", "", false
	}
	return c.Server, c.Principal.Subject, c.Principal.DisplayName, c.Generation, true
}

func aicodexBearer(ctx context.Context, server, generation string) (string, error) {
	return aicodexAuth.bearer(ctx, server, generation)
}

// aicodexBearerAfter401 only refreshes the exact access token the gateway
// rejected as expired. Its caller owns the one retry of the HTTP request.
func aicodexBearerAfter401(ctx context.Context, server, generation, rejectedAccess string) (string, error) {
	return aicodexAuth.bearerRejecting(ctx, server, generation, rejectedAccess)
}

// A server change holds aicodexProfileMu while invalidating discovery and
// any open browser flow.
func cancelAICodexConfigurationLogin() {
	aicodexAuth.beginLogin()
}

func (a *aicodexAuthManager) start(ctx context.Context, raw string) (SignInState, error) {
	server, err := NormalizeAICodexServer(raw)
	if err != nil {
		return SignInState{}, err
	}
	epoch, err := a.beginConfiguredLogin(ctx, server)
	if err != nil {
		return SignInState{}, err
	}
	revision, err := a.process.revision()
	if err != nil {
		return SignInState{}, err
	}
	config, err := a.discover(ctx, server)
	if err != nil {
		return SignInState{}, err
	}
	if err := ctx.Err(); err != nil {
		return SignInState{}, err
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return SignInState{}, errors.New("could not open the AICodex gateway callback on this computer")
	}
	return a.startFlow(server, config, ln, epoch, revision)
}

func (a *aicodexAuthManager) startBroker(ctx context.Context, raw string) (AICodexBrokerAttempt, error) {
	server, err := NormalizeAICodexServer(raw)
	if err != nil {
		return AICodexBrokerAttempt{}, err
	}
	epoch, err := a.beginConfiguredLogin(ctx, server)
	if err != nil {
		return AICodexBrokerAttempt{}, err
	}
	revision, err := a.process.revision()
	if err != nil {
		return AICodexBrokerAttempt{}, err
	}
	state := randomToken(32)
	authorize, callback, err := aicodexDesktopBrokerAuthorization(server, state)
	if err != nil {
		return AICodexBrokerAttempt{}, err
	}
	if err := ctx.Err(); err != nil {
		return AICodexBrokerAttempt{}, err
	}
	flowCtx, cancel := context.WithTimeout(context.Background(), signInTimeout)
	initial := SignInState{ID: randomToken(24), Agent: "aicodex-gateway", State: "waiting", URL: authorize}
	flow := &aicodexLogin{
		epoch: epoch, revision: revision, status: initial, ctx: flowCtx, cancel: cancel,
		server: server, redirect: callback, state: state, broker: true,
	}
	if !a.claimLogin(flow) {
		cancel()
		return AICodexBrokerAttempt{}, errSignInOver
	}
	go func() {
		<-flowCtx.Done()
		if flowCtx.Err() == context.DeadlineExceeded {
			a.endLogin(initial.ID, "failed", "The AICodex gateway sign-in timed out")
		}
	}()
	return AICodexBrokerAttempt{SignInState: initial, CallbackURL: callback.String(), Context: flowCtx, manager: a}, nil
}

// Reserve only after the current configuration is committed. Do not hold
// the profile lock during discovery or while the user is signing in.
func (a *aicodexAuthManager) beginConfiguredLogin(ctx context.Context, server string) (uint64, error) {
	aicodexProfileMu.Lock()
	defer aicodexProfileMu.Unlock()
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	if a.configured != nil && !a.configured(server) {
		return 0, errors.New("configure the AICodex gateway before signing in")
	}
	return a.reserveLogin(ctx)
}

// beginLogin invalidates login state when the configuration changes.
func (a *aicodexAuthManager) beginLogin() uint64 {
	epoch, _ := a.reserveLogin(context.Background())
	return epoch
}

// Reserve the attempt before discovery. The request may be canceled while
// waiting for an existing credential read or write.
func (a *aicodexAuthManager) reserveLogin(ctx context.Context) (uint64, error) {
	a.write.Lock()
	defer a.write.Unlock()
	a.mu.Lock()
	defer a.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	a.epoch++
	if a.login != nil && a.login.status.State == "waiting" {
		a.completeLogin(a.login, "canceled", "", "")
	}
	return a.epoch, nil
}

func (a *aicodexAuthManager) startFlow(server string, config aicodexOAuthConfig, ln net.Listener, epoch uint64, revision string) (SignInState, error) {
	ctx, cancel := context.WithTimeout(context.Background(), signInTimeout)
	redirect := &url.URL{Scheme: "http", Host: ln.Addr().String(), Path: aicodexCallbackPath}
	flow := &aicodexLogin{
		epoch: epoch, revision: revision, ctx: ctx, cancel: cancel, server: server, config: config, redirect: redirect,
		state: randomToken(32), verifier: randomToken(48),
	}
	initial := SignInState{
		ID: randomToken(24), Agent: "aicodex-gateway", State: "waiting",
		URL: config.authorizationURL(redirect.String(), flow.state, randomToken(32), flow.verifier),
	}
	flow.status = initial

	if !a.claimLogin(flow) {
		cancel()
		_ = ln.Close()
		return SignInState{}, errSignInOver
	}

	srv := &http.Server{
		Handler:           http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { a.callback(flow, w, r) }),
		ReadHeaderTimeout: 5 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	go func() {
		if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
			a.endLogin(initial.ID, "failed", "The AICodex gateway callback stopped")
		}
	}()
	go func() {
		<-ctx.Done()
		if ctx.Err() == context.DeadlineExceeded {
			a.endLogin(initial.ID, "failed", "The AICodex gateway sign-in timed out")
		}
		end, release := context.WithTimeout(context.Background(), 2*time.Second)
		defer release()
		if srv.Shutdown(end) != nil {
			_ = srv.Close()
		}
	}()
	return initial, nil
}

func (a *aicodexAuthManager) claimLogin(flow *aicodexLogin) bool {
	a.write.Lock()
	defer a.write.Unlock()
	configured := a.configured == nil || a.configured(flow.server)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.epoch != flow.epoch || !configured {
		return false
	}
	a.login = flow
	return true
}

func (a *aicodexAuthManager) status(id string) (SignInState, bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.login == nil || a.login.status.ID != id {
		return SignInState{}, false
	}
	return a.login.status, true
}

func (a *aicodexAuthManager) endLogin(id, state, message string) {
	a.write.Lock()
	defer a.write.Unlock()
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.login != nil && a.login.status.ID == id && a.login.status.State == "waiting" {
		a.completeLogin(a.login, state, "", message)
	}
}

// completeLogin requires mu and clears the authorization URL once it can no
// longer be used. The caller serializes changes to a pending flow with write.
func (a *aicodexAuthManager) completeLogin(flow *aicodexLogin, state, display, message string) {
	flow.status.State, flow.status.URL = state, ""
	flow.status.User, flow.status.Error = display, message
	flow.cancel()
}

func (a *aicodexAuthManager) callback(flow *aicodexLogin, w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	query, err := url.ParseQuery(r.URL.RawQuery)
	if r.Method != http.MethodGet || r.Host != flow.redirect.Host || r.URL.EscapedPath() != aicodexCallbackPath ||
		err != nil || len(query["state"]) != 1 ||
		subtle.ConstantTimeCompare([]byte(query.Get("state")), []byte(flow.state)) != 1 {
		signinpage.Write(w, http.StatusBadRequest, false, "AICodex gateway", "This sign-in response could not be verified.")
		return
	}
	code, denied := query.Get("code"), query.Get("error")
	issuer, reportsIssuer := query["iss"]
	if (code == "") == (denied == "") || len(code) > 8192 || len(query["code"]) > 1 || len(query["error"]) > 1 ||
		reportsIssuer && (len(issuer) != 1 || issuer[0] != flow.config.Issuer) {
		signinpage.Write(w, http.StatusBadRequest, false, "AICodex gateway", "This sign-in response is invalid.")
		return
	}

	id := flow.status.ID
	if !a.claimCodeExchange(flow) {
		signinpage.Write(w, http.StatusBadRequest, false, "AICodex gateway", "This sign-in has already ended.")
		return
	}
	if denied != "" {
		a.endLogin(id, "canceled", "The AICodex authorization was declined or canceled")
		signinpage.Write(w, http.StatusBadRequest, false, "AICodex gateway", "Authorization was not completed.")
		return
	}

	if err := a.exchange(flow, code); err != nil {
		a.endLogin(id, "failed", err.Error())
		signinpage.Write(w, http.StatusBadRequest, false, "AICodex gateway", "Login could not be completed. Return to Pigeon for details.")
		return
	}
	signinpage.Write(w, http.StatusOK, true, "AICodex gateway", "Signed in. You can return to Pigeon.")
}

func (a *aicodexAuthManager) claimCodeExchange(flow *aicodexLogin) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.login != flow || flow.status.State != "waiting" || flow.exchanged || flow.ctx.Err() != nil {
		return false
	}
	flow.exchanged = true
	return true
}

func (a *aicodexAuthManager) brokerCallback(id, callback string) {
	a.mu.Lock()
	flow := a.login
	matches := flow != nil && flow.broker && flow.status.ID == id
	a.mu.Unlock()
	if !matches || !a.claimCodeExchange(flow) {
		return
	}
	code, denied, err := parseAICodexDesktopBrokerCallback(flow.redirect, callback, flow.state)
	if err != nil {
		a.endLogin(id, "failed", "This sign-in response could not be verified.")
		return
	}
	if denied {
		a.endLogin(id, "canceled", "The AICodex authorization was declined or canceled")
		return
	}
	broker, tokens, principal, err := a.desktopBrokerExchange(flow.ctx, flow.server, code, flow.state, flow.redirect.String())
	if err == nil {
		next := &aicodexCredential{Server: flow.server, Desktop: broker, Principal: principal, Generation: randomToken(24)}
		next.apply(tokens)
		err = a.persistSignIn(flow, next)
	}
	if err != nil {
		a.endLogin(id, "failed", err.Error())
	}
}

func (a *aicodexAuthManager) exchange(flow *aicodexLogin, code string) error {
	if a.configured != nil && !a.configured(flow.server) {
		return errSignInOver
	}
	tokens, err := a.token(flow.ctx, flow.config, url.Values{
		"grant_type": {"authorization_code"}, "redirect_uri": {flow.redirect.String()},
		"code": {code}, "code_verifier": {flow.verifier},
	})
	if err != nil {
		return err
	}
	if tokens.Refresh == "" {
		return errors.New("AICodex identity did not authorize a renewable desktop session")
	}
	next := &aicodexCredential{
		Server: flow.server, Config: flow.config, Generation: randomToken(24),
	}
	next.apply(tokens)
	principal, err := a.identify(flow.ctx, flow.server, tokens.Access)
	if err != nil {
		return err
	}
	next.Principal = principal
	return a.persistSignIn(flow, next)
}

func (a *aicodexAuthManager) persistSignIn(flow *aicodexLogin, next *aicodexCredential) error {
	signedIn := false
	defer func() {
		if signedIn {
			a.changed()
		}
	}()
	// Configure and Remove take these locks in the same order. Otherwise
	// Configure can see no credential, then replace the server just after a
	// callback saves a credential for the previous server.
	aicodexProfileMu.Lock()
	defer aicodexProfileMu.Unlock()
	release, err := a.process.lock()
	if err != nil {
		return err
	}
	defer release()
	revision, err := a.process.revision()
	if err != nil {
		return err
	}
	if revision != flow.revision {
		return errSignInOver
	}
	a.write.Lock()
	a.mu.Lock()
	active := a.login == flow && a.epoch == flow.epoch && flow.status.State == "waiting" && flow.ctx.Err() == nil
	a.mu.Unlock()
	if !active || a.configured != nil && !a.configured(flow.server) {
		a.write.Unlock()
		return errSignInOver
	}
	if err := a.process.change(next.Generation); err != nil {
		a.write.Unlock()
		return err
	}
	if err := a.store.save(next); err != nil {
		// A failed overwrite can leave the previous session intact. Restore
		// its revision only after verifying that the secure store still has it.
		if a.process != nil && aicodexHasCredential(revision) {
			if saved, readErr := a.store.load(); readErr == nil && saved != nil && saved.Generation == revision {
				err = errors.Join(err, a.process.change(revision))
			}
		}
		a.write.Unlock()
		return err
	}
	a.mu.Lock()
	a.revision = next.Generation
	a.setCredential(next)
	a.completeLogin(flow, "done", next.Principal.DisplayName, "")
	a.mu.Unlock()
	a.write.Unlock()
	signedIn = true
	return nil
}

func (a *aicodexAuthManager) changed() {
	if a.onChanged != nil {
		a.onChanged()
	}
}

func (a *aicodexAuthManager) current() (*aicodexCredential, error) {
	revision, err := a.process.revision()
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	if a.signingOut > 0 || a.credentialCached(revision) {
		c, err := a.currentLocked()
		a.mu.Unlock()
		return c, err
	}
	if a.process != nil && !a.loaded && !aicodexHasCredential(revision) {
		a.revision = revision
		a.setCredential(nil)
		a.mu.Unlock()
		return nil, ErrAICodexLoginRequired
	}
	a.mu.Unlock()

	release, err := a.process.lock()
	if err != nil {
		return nil, err
	}
	defer release()
	a.write.Lock()
	defer a.write.Unlock()
	revision, err = a.process.revision()
	if err != nil {
		return nil, err
	}
	a.mu.Lock()
	if a.signingOut > 0 || a.credentialCached(revision) {
		defer a.mu.Unlock()
		return a.currentLocked()
	}
	a.mu.Unlock()

	var c *aicodexCredential
	if a.process == nil || aicodexHasCredential(revision) {
		c, err = a.store.load()
		if a.process != nil && err == nil && (c == nil || c.Generation != revision) {
			err = ErrAICodexLoginRequired
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.revision = revision
	a.setCredential(c)
	a.loadErr = err
	if err != nil {
		delay := aicodexCredentialRetry
		if errors.Is(err, errKeychainRefused) || errors.Is(err, errKeychainNoAnswer) {
			delay = keychainDeniedTTL
		}
		a.retryAfter = time.Now().Add(delay)
	}
	return a.currentLocked()
}

// credentialCached requires mu. A transient credential-store failure can
// recover once the retry delay elapses, for example after unlocking Keychain.
func (a *aicodexAuthManager) credentialCached(revision string) bool {
	return a.loaded && (a.process == nil || a.revision == revision) &&
		(a.loadErr == nil || errors.Is(a.loadErr, ErrAICodexLoginRequired) || time.Now().Before(a.retryAfter))
}

func (a *aicodexAuthManager) currentLocked() (*aicodexCredential, error) {
	if a.signingOut > 0 {
		return nil, ErrAICodexLoginRequired
	}
	if a.loadErr != nil {
		return nil, a.loadErr
	}
	if a.credential == nil {
		return nil, ErrAICodexLoginRequired
	}
	return a.credential, nil
}

// setCredential requires mu. A generation is immutable and can be carried in
// captured provider candidates. Any outstanding refresh is no longer current.
func (a *aicodexAuthManager) setCredential(next *aicodexCredential) {
	if a.refresh != nil {
		a.refresh.cancel()
	}
	a.credential, a.refresh, a.loadErr, a.loaded = next, nil, nil, true
	a.retryAfter = time.Time{}
}

func (a *aicodexAuthManager) signOut() error {
	a.write.Lock()
	revision, revisionErr := a.process.revision()
	a.mu.Lock()
	a.epoch++
	a.signingOut++
	if a.login != nil && a.login.status.State == "waiting" {
		a.completeLogin(a.login, "canceled", "", "")
	}
	a.setCredential(nil)
	a.mu.Unlock()
	a.write.Unlock()

	// Cancel local rotation before waiting on the process lock. Preserve a
	// new sign-in that committed in this or another process while we waited.
	err := revisionErr
	var release func()
	if err == nil {
		release, err = a.process.lock()
	}
	if err == nil {
		a.write.Lock()
		a.mu.Lock()
		replaced := a.credential != nil
		a.mu.Unlock()
		if !replaced {
			current, readErr := a.process.revision()
			switch {
			case readErr != nil:
				err = readErr
			case current == revision || !aicodexHasCredential(current):
				err = a.removeSession()
			}
		}
		a.write.Unlock()
		release()
	}
	a.mu.Lock()
	a.signingOut--
	a.mu.Unlock()
	a.changed()
	return err
}

// removeSession requires write plus the process lock. Withdraw the revision
// first so another process cannot use a secret the keychain refused to delete.
func (a *aicodexAuthManager) removeSession() error {
	if a.process == nil {
		return a.store.remove()
	}
	previous, err := a.process.revision()
	if err != nil {
		return err
	}
	id := randomToken(24)
	// An untouched profile has nothing to delete. A new revision still
	// cancels an authorization pending in a different process.
	if previous == "" || strings.HasPrefix(previous, aicodexCleanRevision) {
		return a.changeSessionRevision(aicodexCleanRevision + id)
	}
	if err := a.changeSessionRevision(aicodexPendingRemoval + id); err != nil {
		return err
	}
	if err := a.store.remove(); err != nil {
		return err
	}
	return a.changeSessionRevision(aicodexCleanRevision + id)
}

func (a *aicodexAuthManager) changeSessionRevision(revision string) error {
	if err := a.process.change(revision); err != nil {
		return err
	}
	a.mu.Lock()
	a.revision = revision
	a.mu.Unlock()
	return nil
}
