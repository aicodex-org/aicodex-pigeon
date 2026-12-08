package provider

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yetone/magpie/internal/catalog"
	"github.com/yetone/magpie/internal/filememo"
)

// The API-key pilot and the signed-in supplier have distinct model references.
const (
	AICodexGatewayID    = "aicodex-gateway"
	AICodexGatewayKeyID = "aicodex-gateway-key"
	aicodexDefaultBase  = "https://ai.leagsoft.com/v1"
	aicodexListRenew    = 3 * time.Minute
	aicodexListLifetime = 5 * time.Minute
)

// IsAICodexGatewayID reports the reserved IDs of the two enterprise providers.
func IsAICodexGatewayID(id string) bool {
	return strings.EqualFold(id, AICodexGatewayID) || strings.EqualFold(id, AICodexGatewayKeyID)
}

// IsAICodexGatewayRef recognizes direct selections even when their provider
// or model is unavailable.
func IsAICodexGatewayRef(ref string) bool {
	id, model, direct := strings.Cut(ref, "/")
	return direct && model != "" && IsAICodexGatewayID(id)
}

// IsAICodexGateway also recognizes saved copies of the key preset.
func (p Provider) IsAICodexGateway() bool {
	return IsAICodexGatewayID(p.ID) || p.Preset == AICodexGatewayKeyID
}

// DefaultAgentEntries leaves enterprise routes for clients that use a named,
// explicitly scoped key. The supplied catalogs already omit enterprise groups.
func DefaultAgentEntries(entries []Entry) []Entry {
	drop := func(e Entry) bool {
		return e.Group == "" && e.Provider != nil && e.Provider.IsAICodexGateway()
	}
	for i, e := range entries {
		if drop(e) {
			out := slices.Clone(entries)
			return append(out[:i], slices.DeleteFunc(out[i+1:], drop)...)
		}
	}
	return entries
}

// NormalizeAICodexServer returns the HTTPS deployment root. The inference
// base is that root plus /v1, while login endpoints are under /api.
func NormalizeAICodexServer(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.Opaque != "" || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" ||
		strings.ContainsAny(raw, "#\\") || u.RawPath != "" {
		return "", errors.New("AICodex Gateway needs an HTTPS server address without credentials, query or fragment")
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return "", errors.New("AICodex Gateway cannot point to this computer")
	}
	if ip, err := netip.ParseAddr(host); err == nil && !aicodexRemoteIP(ip) {
		return "", errors.New("AICodex Gateway cannot point to this computer")
	}
	port := u.Port()
	if port != "" {
		if number, err := strconv.ParseUint(port, 10, 16); err != nil || number == 0 {
			return "", errors.New("AICodex Gateway server port is invalid")
		}
	}
	if strings.Contains(host, ":") {
		u.Host = "[" + host + "]"
	} else {
		u.Host = host
	}
	if port != "" && port != "443" {
		u.Host = net.JoinHostPort(host, port)
	}
	if u.Path != "" && path.Clean(u.Path) != strings.TrimRight(u.Path, "/") && strings.TrimRight(u.Path, "/") != "" {
		return "", errors.New("AICodex Gateway server path is invalid")
	}
	u.Path = strings.TrimSuffix(strings.TrimRight(u.Path, "/"), "/v1")
	if strings.HasSuffix(u.Path, "/v1") {
		return "", errors.New("AICodex Gateway server path is invalid")
	}
	return u.String(), nil
}

// aicodexRemoteIP leaves private enterprise networks available but forbids
// hosts addressed on this machine, including its non-loopback interfaces.
func aicodexRemoteIP(ip netip.Addr) bool {
	ip = ip.Unmap().WithZone("")
	if !ip.IsGlobalUnicast() {
		return false
	}
	ifaces, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, address := range ifaces {
		if local, err := netip.ParsePrefix(address.String()); err == nil && local.Addr().Unmap() == ip {
			return false
		}
	}
	return true
}

// aicodexGatewayDial checks the very IP it dials, so a hostname resolving
// to Pigeon's own listener cannot bypass the URL checks.
func aicodexGatewayDial(ctx context.Context, network, address string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	addresses, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	for _, ip := range addresses {
		if !aicodexRemoteIP(ip) {
			return nil, errors.New("AICodex Gateway resolved to an invalid or local address")
		}
	}
	dialer := net.Dialer{Timeout: 10 * time.Second}
	var dialErr error
	for _, ip := range addresses {
		conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return conn, nil
		}
		dialErr = err
	}
	if dialErr == nil {
		dialErr = errors.New("AICodex Gateway did not resolve to an IP address")
	}
	return nil, dialErr
}

var aicodexModelTransport = sync.OnceValue(func() *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.DialContext = aicodexGatewayDial
	return transport
})

var aicodexTestHTTP atomic.Pointer[http.Client]

// AICodexGatewayHTTPClientForTest allows synthetic TLS fixtures to exercise
// HTTPS-only production paths without redirecting a deployed client.
func AICodexGatewayHTTPClientForTest(client *http.Client) (restore func()) {
	before := aicodexTestHTTP.Swap(client)
	return func() { aicodexTestHTTP.Store(before) }
}

func aicodexModelClient(timeout time.Duration) *http.Client {
	transport := http.RoundTripper(aicodexModelTransport())
	if fixture := aicodexTestHTTP.Load(); fixture != nil && fixture.Transport != nil {
		transport = fixture.Transport
	}
	return &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// AICodexGatewayStatus contains the local configuration and sign-in
// summary. A successful empty gateway response has zero models and no error.
type AICodexGatewayStatus struct {
	Server            string `json:"server"`
	Configured        bool   `json:"configured"`
	Enabled           bool   `json:"enabled"`
	CredentialPresent bool   `json:"credentialPresent"`
	ModelCount        int    `json:"modelCount"`
	DisplayName       string `json:"displayName,omitempty"`
	Error             string `json:"error,omitempty"`
}

func aicodexProfile(f file) (int, Provider) {
	i := slices.IndexFunc(f.Providers, func(p Provider) bool { return p.ID == AICodexGatewayID })
	if i < 0 {
		return -1, Provider{}
	}
	return i, f.Providers[i]
}

// activeAICodexProfile never restores an enabled enterprise account from a
// backup of a corrupt settings file.
func activeAICodexProfile() (Provider, error) {
	f, err := filememo.Read("providers", Path(), parseProviders)
	if errors.Is(err, os.ErrNotExist) {
		return Provider{}, nil
	}
	if err != nil {
		return Provider{}, err
	}
	_, p := aicodexProfile(f)
	return p, nil
}

// GetAICodexGatewayStatus describes the official supplier even when no
// credential has been obtained yet.
func GetAICodexGatewayStatus() AICodexGatewayStatus {
	p, err := activeAICodexProfile()
	if err != nil || p.AICodexServer == "" {
		return AICodexGatewayStatus{}
	}
	server, _, label, generation, ok := aicodexCredentialStatus()
	status := AICodexGatewayStatus{
		Server:            p.AICodexServer,
		Configured:        p.AICodexServer != "",
		Enabled:           p.AICodexServer != "" && !p.Off,
		CredentialPresent: ok && p.AICodexServer != "" && server == p.AICodexServer,
	}
	if status.CredentialPresent {
		status.DisplayName = aicodexAccountLabel(label)
		models, _, ready, listError := readAICodexCatalog(AICodexGatewayID, generation)
		if !ready && listError == "" {
			listError = "model_refresh_required"
		}
		status.ModelCount, status.Error = len(models), listError
	}
	return status
}

// aicodexAccountLabel preserves just the first character of the identity.
func aicodexAccountLabel(label string) string {
	label = strings.TrimSpace(label)
	for _, r := range label {
		return string(r) + "•••"
	}
	return ""
}

var aicodexProfileMu sync.Mutex

// ConfigureAICodexGateway sets the locally trusted destination before
// login. Changing it requires signing out first. An unchanged destination
// leaves the active credential, selections and switch intact.
func ConfigureAICodexGateway(raw string) error {
	server, err := NormalizeAICodexServer(raw)
	if err != nil {
		return err
	}
	aicodexProfileMu.Lock()
	defer aicodexProfileMu.Unlock()
	f, err := read()
	if err != nil {
		return err
	}
	i, p := aicodexProfile(f)
	if i >= 0 && p.AICodexServer == "" && hasEndpoint(p) {
		return errors.New("rename the existing custom provider with pigeon provider set aicodex-gateway id=aicodex-gateway-custom before configuring enterprise sign-in")
	}
	if p.AICodexServer == server {
		return nil
	}
	if p.AICodexServer != "" {
		if old, _, _, _, ok := aicodexCredentialStatus(); ok && old != server {
			return errors.New("sign out of AICodex Gateway before changing its server")
		}
	}
	cancelAICodexConfigurationLogin()
	p = Provider{ID: AICodexGatewayID, AICodexServer: server, ThisDevice: true, Off: true}
	if i < 0 {
		f.Providers = append(f.Providers, p)
	} else {
		f.Providers[i] = p
	}
	return store(f)
}

// SetAICodexGatewayEnabled changes the switch without reseating any agent
// on a model at a different provider.
func SetAICodexGatewayEnabled(enabled bool) error {
	aicodexProfileMu.Lock()
	defer aicodexProfileMu.Unlock()
	f, err := read()
	if err != nil {
		return err
	}
	i, p := aicodexProfile(f)
	if i < 0 || p.AICodexServer == "" {
		return errors.New("configure AICodex Gateway first")
	}
	if enabled {
		server, _, _, _, ok := aicodexCredentialStatus()
		if !ok || server != p.AICodexServer {
			return errors.New("sign in to AICodex Gateway first")
		}
	}
	if p.Off == !enabled {
		return nil
	}
	p.Off = !enabled
	f.Providers[i] = p
	if err := store(f); err != nil {
		return err
	}
	if enabled {
		wakeNewListFetch()
	}
	return nil
}

// RemoveAICodexGateway clears the credential before removing the local
// profile. Historical model refs still designate this supplier.
func RemoveAICodexGateway() error {
	aicodexProfileMu.Lock()
	defer aicodexProfileMu.Unlock()
	if err := AICodexSignOut(); err != nil {
		return err
	}
	f, err := read()
	if err != nil {
		return err
	}
	i, _ := aicodexProfile(f)
	if i < 0 {
		return nil
	}
	f.Providers = slices.Delete(f.Providers, i, i+1)
	f.Order = slices.DeleteFunc(f.Order, func(id string) bool { return id == AICodexGatewayID })
	return store(f)
}

// aicodexAccount takes its endpoints and credential generation from the
// same configured, signed-in deployment. A model request holding an old
// Account cannot borrow a newly signed-in user's credential.
func aicodexAccount() (Provider, bool) {
	p, err := activeAICodexProfile()
	if err != nil {
		return Provider{}, false
	}
	return aicodexAccountFor(p)
}

func aicodexAccountFor(p Provider) (Provider, bool) {
	if p.AICodexServer == "" {
		return Provider{}, false
	}
	server, _, label, generation, ok := aicodexCredentialStatus()
	if !ok || generation == "" || server == "" || server != p.AICodexServer {
		return Provider{}, false
	}
	base := server + "/v1"
	p.Name = "AICodex Gateway"
	p.Responses, p.Chat = base, base
	p.BaseAPI = string(Responses)
	p.Account = &Account{Agent: AICodexGatewayID, User: aicodexAccountLabel(label), aicodexGeneration: generation}
	p = p.withAICodexPolicy()
	p.Account.fetch = p.fetchAICodexModels
	return p, true
}

func (p Provider) withAICodexPolicy() Provider {
	if p.Icon == "pigeon-favicon" {
		p.Icon = AICodexGatewayID
	}
	p.Socket = SocketOff
	p.ThisDevice, p.NoStandIn = true, true
	p.NativeCompaction, p.StreamOff = false, false
	p.Fallback, p.PassHeaders, p.AutoInclude = nil, nil, nil
	return p
}

func (p Provider) aicodexInferenceBase() string {
	if base := p.Base(Responses); base != "" {
		return base
	}
	return p.Base(Chat)
}

func (p Provider) checkAICodexKeyProvider() error {
	if p.ID != AICodexGatewayKeyID {
		return errors.New("AICodex Gateway API Key has a reserved supplier ID")
	}
	if p.Key == "" || len(p.Keys) > 0 {
		return errors.New("AICodex Gateway API Key accepts exactly one key")
	}
	root, err := NormalizeAICodexServer(p.aicodexInferenceBase())
	if err != nil {
		return err
	}
	base := root + "/v1"
	if (p.Chat != "" && p.Base(Chat) != base) || (p.Responses != "" && p.Base(Responses) != base) ||
		p.Anthropic != "" || p.Gemini != "" || p.ModelsURL != "" || p.Decide != "" {
		return errors.New("AICodex Gateway uses the same HTTPS /v1 base for its OpenAI APIs and model list")
	}
	return nil
}

// RefreshAICodexGateway refreshes entitlements with the signed-in account,
// including a provider configured but currently switched off.
func RefreshAICodexGateway(ctx context.Context) ([]catalog.Model, error) {
	p, ok := aicodexAccount()
	if !ok {
		return nil, errors.New("sign in to AICodex Gateway first")
	}
	return p.fetchAICodexModels(ctx)
}

type aicodexCatalog struct {
	generation       string
	models           []catalog.Model
	hasGatewayModels bool
	at               time.Time
	err              string
}

var aicodexCatalogs = struct {
	sync.RWMutex
	list map[string]aicodexCatalog
}{list: make(map[string]aicodexCatalog)}

// AICodexCredentialChanged decouples login and provider listing without
// retaining a catalog from the previous credential generation.
func AICodexCredentialChanged() {
	aicodexCatalogs.Lock()
	delete(aicodexCatalogs.list, AICodexGatewayID)
	aicodexCatalogs.Unlock()
	notifyAICodexCatalog()
	wakeNewListFetch()
}

func notifyAICodexCatalog() {
	catalog.Touched()
}

func (p Provider) aicodexCatalogIdentity() (string, string, bool) {
	if p.ID == AICodexGatewayID {
		if p.Account == nil || p.Account.aicodexGeneration == "" || p.AICodexServer == "" {
			return "", "", false
		}
		return p.AICodexServer, p.Account.aicodexGeneration, true
	}
	if err := p.checkAICodexKeyProvider(); err != nil {
		return "", "", false
	}
	server, err := NormalizeAICodexServer(p.aicodexInferenceBase())
	if err != nil || p.Key == "" {
		return "", "", false
	}
	digest := sha256.Sum256([]byte(p.Key))
	return server, server + "|" + hex.EncodeToString(digest[:]), true
}

func readAICodexCatalog(id, generation string) ([]catalog.Model, time.Time, bool, string) {
	aicodexCatalogs.RLock()
	result, exists := aicodexCatalogs.list[id]
	aicodexCatalogs.RUnlock()
	if !exists || result.generation != generation {
		return nil, time.Time{}, false, ""
	}
	if result.err != "" {
		return nil, time.Time{}, false, result.err
	}
	if time.Since(result.at) >= aicodexListLifetime {
		return nil, result.at, false, ""
	}
	if len(result.models) == 0 && result.hasGatewayModels {
		return nil, result.at, true, "model_protocol_unsupported"
	}
	return result.models, result.at, true, ""
}

func (p Provider) aicodexLive() ([]catalog.Model, time.Time, bool) {
	_, generation, ok := p.aicodexCatalogIdentity()
	if !ok {
		return nil, time.Time{}, false
	}
	ms, at, current, _ := readAICodexCatalog(p.ID, generation)
	if !current {
		return nil, at, false
	}
	return p.aicodexModelsOnConfiguredAPIs(ms), at, true
}

func (p Provider) aicodexModelsOnConfiguredAPIs(ms []catalog.Model) []catalog.Model {
	return slices.DeleteFunc(slices.Clone(ms), func(m catalog.Model) bool {
		return !slices.ContainsFunc(m.APIs, func(api string) bool { return p.Base(Protocol(api)) != "" })
	})
}

func (p Provider) aicodexCredential(ctx context.Context, server, generation string) (string, error) {
	if p.ID == AICodexGatewayID {
		return aicodexBearer(ctx, server, generation)
	}
	return p.Key, nil
}

var aicodexCatalogFetch = make(chan struct{}, 1)

func (p Provider) fetchAICodexModels(ctx context.Context) ([]catalog.Model, error) {
	server, generation, ok := p.aicodexCatalogIdentity()
	if !ok {
		return nil, errors.New("AICodex Gateway has no usable credential or server")
	}
	// One writer gives concurrent refreshes a definite publication order.
	// A credential change is checked again after the response.
	select {
	case aicodexCatalogFetch <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	list, err := p.requestAICodexModels(ctx, server, generation)
	if p.ID == AICodexGatewayID {
		currentServer, _, _, currentGeneration, ok := aicodexCredentialStatus()
		if !ok || server != currentServer || generation != currentGeneration {
			<-aicodexCatalogFetch
			return nil, errors.New("AICodex Gateway account changed during model refresh")
		}
	}
	result := aicodexCatalog{
		generation: generation, models: list.models, hasGatewayModels: list.hasGatewayModels, at: time.Now(),
	}
	if err != nil {
		result.err = "model_refresh_failed"
	}
	aicodexCatalogs.Lock()
	previous := aicodexCatalogs.list[p.ID]
	aicodexCatalogs.list[p.ID] = result
	aicodexCatalogs.Unlock()
	<-aicodexCatalogFetch
	if previous.generation != generation || previous.err != result.err || result.at.Sub(previous.at) >= aicodexListLifetime ||
		previous.hasGatewayModels != result.hasGatewayModels || !sameAICodexModels(previous.models, list.models) {
		notifyAICodexCatalog()
	}
	active, _, _ := p.aicodexLive()
	return active, err
}

func sameAICodexModels(a, b []catalog.Model) bool {
	return slices.EqualFunc(a, b, func(a, b catalog.Model) bool {
		return a.ID == b.ID && a.Name == b.Name && slices.Equal(a.APIs, b.APIs)
	})
}

type aicodexModelList struct {
	models           []catalog.Model
	hasGatewayModels bool
}

func (p Provider) requestAICodexModels(ctx context.Context, server, generation string) (aicodexModelList, error) {
	credential, err := p.aicodexCredential(ctx, server, generation)
	if err != nil {
		return aicodexModelList{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, server+"/v1/models", nil)
	if err != nil {
		return aicodexModelList{}, err
	}
	req.Header.Set("Authorization", "Bearer "+credential)
	res, err := p.doAICodexAccessRequest(aicodexModelClient(15*time.Second), req, server, generation)
	if err != nil {
		return aicodexModelList{}, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return aicodexModelList{}, fmt.Errorf("AICodex Gateway model refresh failed (HTTP %d)", res.StatusCode)
	}
	return decodeAICodexModels(io.LimitReader(res.Body, 8<<20))
}

// listAICodexDraft reads the supplied draft key's directory without
// publishing it to any existing supplier. Saving and fetching are separate
// because a changed API key has a different entitlement set.
func (p Provider) listAICodexDraft(ctx context.Context) ([]catalog.Model, error) {
	server, generation, ok := p.aicodexCatalogIdentity()
	if !ok {
		return nil, errors.New("AICodex Gateway has no usable credential or server")
	}
	list, err := p.requestAICodexModels(ctx, server, generation)
	return p.aicodexModelsOnConfiguredAPIs(list.models), err
}

func decodeAICodexModels(r io.Reader) (aicodexModelList, error) {
	var payload struct {
		Data []struct {
			ID        string   `json:"id"`
			Name      string   `json:"display_name"`
			Endpoints []string `json:"supported_endpoint_types"`
		} `json:"data"`
	}
	decoder := json.NewDecoder(r)
	if err := decoder.Decode(&payload); err != nil || payload.Data == nil || decoder.Decode(new(any)) != io.EOF {
		return aicodexModelList{}, errors.New("AICodex Gateway model list is invalid")
	}
	list := aicodexModelList{hasGatewayModels: len(payload.Data) > 0}
	seen := make(map[string]bool, len(payload.Data))
	for _, entry := range payload.Data {
		if entry.ID == "" || strings.TrimSpace(entry.ID) != entry.ID || seen[entry.ID] {
			return aicodexModelList{}, errors.New("AICodex Gateway model list has an invalid or duplicate model ID")
		}
		seen[entry.ID] = true
		var apis []string
		if slices.Contains(entry.Endpoints, "openai-response") {
			apis = append(apis, string(Responses))
		}
		if slices.Contains(entry.Endpoints, "openai") {
			apis = append(apis, string(Chat))
		}
		if len(apis) != 0 {
			name := entry.Name
			if name == "" {
				name = entry.ID
			}
			list.models = append(list.models, catalog.Model{ID: entry.ID, Name: name, APIs: apis})
		}
	}
	return list, nil
}

// AICodexModelAuthorized is the final supplier entitlement check before
// route selection. Explicit routes and user picks cannot add entitlements.
func (p Provider) AICodexModelAuthorized(model string) bool {
	if !p.IsAICodexGateway() || !p.On() || p.ServesNone() || p.waitsForPicks() {
		return false
	}
	if p.ID == AICodexGatewayID && !p.aicodexSessionCurrent() {
		return false
	}
	if len(p.Models) > 0 && !slices.Contains(p.Models, p.ListedModelID(model)) {
		return false
	}
	models, _, ok := p.aicodexLive()
	return ok && slices.ContainsFunc(models, func(m catalog.Model) bool { return m.ID == p.OwnModelID(model) })
}

func (p Provider) aicodexSessionCurrent() bool {
	if p.Account == nil {
		return false
	}
	current, ok := aicodexAccount()
	return ok && !current.Off && current.Account.aicodexGeneration == p.Account.aicodexGeneration
}

// AICodexHistoryScope identifies a current enterprise session and endpoint
// without exposing its credential. History from a different scope cannot
// be attached to a new upstream turn.
func (p Provider) AICodexHistoryScope() string {
	if !p.IsAICodexGateway() || !p.On() || p.ID == AICodexGatewayID && !p.aicodexSessionCurrent() {
		return ""
	}
	server, generation, ok := p.aicodexCatalogIdentity()
	if !ok {
		return ""
	}
	digest := sha256.Sum256([]byte(p.ID + "\x00" + server + "\x00" + generation))
	return hex.EncodeToString(digest[:])
}

type aicodexInferenceKey struct{}
type aicodexInference struct{ provider, model string }
type aicodexDestinationKey struct{}
type aicodexDestination struct{ url, model string }

func aicodexInferencePath(proto Protocol) string {
	switch proto {
	case Responses:
		return "/v1/responses"
	case Chat:
		return "/v1/chat/completions"
	}
	return ""
}

// WithAICodexInference carries the gateway's successful inbound key and
// route authorization into the corresponding upstream request only.
func WithAICodexInference(ctx context.Context, providerID, model string) context.Context {
	return context.WithValue(ctx, aicodexInferenceKey{}, aicodexInference{providerID, model})
}

func (p Provider) signAICodexInference(ctx context.Context, req *http.Request, proto Protocol, body []byte) error {
	grant, ok := ctx.Value(aicodexInferenceKey{}).(aicodexInference)
	if !ok || grant.provider != p.ID || !p.AICodexModelAuthorized(grant.model) {
		return errors.New("AICodex Gateway inference requires a permitted enterprise model route")
	}
	server, generation, ok := p.aicodexCatalogIdentity()
	if !ok {
		return errors.New("AICodex Gateway has no usable credential or server")
	}
	suffix := aicodexInferencePath(proto)
	if suffix == "" {
		return errors.New("AICodex Gateway inference protocol is unavailable")
	}
	if req.Method != http.MethodPost || req.URL.String() != server+suffix || req.Host != "" && req.Host != req.URL.Host ||
		!slices.Contains(p.ListedAPIs(grant.model), proto) {
		return errors.New("AICodex Gateway inference does not match the authorized endpoint")
	}
	var payload struct {
		Model string `json:"model"`
	}
	if json.Unmarshal(body, &payload) != nil || payload.Model != p.OwnModelID(grant.model) {
		return errors.New("AICodex Gateway inference does not match the authorized model")
	}
	token, err := p.aicodexCredential(ctx, server, generation)
	if err != nil {
		return err
	}
	for name := range req.Header {
		if strings.EqualFold(name, "Authorization") || strings.EqualFold(name, "x-api-key") || strings.EqualFold(name, "api-key") {
			delete(req.Header, name)
		}
	}
	req.Header.Set("Authorization", "Bearer "+token)
	*req = *req.WithContext(context.WithValue(req.Context(), aicodexDestinationKey{}, aicodexDestination{req.URL.String(), grant.model}))
	return nil
}

// aicodexInferenceCurrent checks the live profile before a signed request
// goes out. A queued or in-flight snapshot must stop using an old key or
// model selection if it has since been changed or disabled.
func (p Provider) aicodexInferenceCurrent(model string) bool {
	var current Provider
	if p.ID == AICodexGatewayID {
		stored, err := filememo.ReadNow("providers", Path(), parseProviders)
		if err != nil {
			return false
		}
		_, profile := aicodexProfile(stored)
		var ok bool
		current, ok = aicodexAccountFor(profile)
		if !ok || p.Account == nil || current.Account.aicodexGeneration != p.Account.aicodexGeneration {
			return false
		}
	} else {
		stored, err := filememo.ReadNow("providers-own", Path(), parseOwn)
		if err != nil {
			return false
		}
		var ok bool
		current, ok = find(stored.own, p.ID)
		if !ok || current.Key != p.Key || current.aicodexInferenceBase() != p.aicodexInferenceBase() {
			return false
		}
	}
	return !current.Hidden && current.Base(Responses) == p.Base(Responses) && current.Base(Chat) == p.Base(Chat) &&
		current.OwnModelID(model) == p.OwnModelID(model) && current.AICodexModelAuthorized(model)
}

func (p Provider) sendAICodexInference(client *http.Client, req *http.Request) (*http.Response, error) {
	destination, ok := req.Context().Value(aicodexDestinationKey{}).(aicodexDestination)
	if !ok || req.Method != http.MethodPost || req.URL.String() != destination.url || req.Host != "" && req.Host != req.URL.Host {
		return nil, errors.New("AICodex Gateway request has an unsigned destination")
	}
	if !p.aicodexInferenceCurrent(destination.model) {
		return nil, errors.New("AICodex Gateway model access changed before the request was sent")
	}
	server, generation, ok := p.aicodexCatalogIdentity()
	if !ok {
		return nil, errors.New("AICodex Gateway has no usable credential or server")
	}
	req.Header.Del(ConversationHeader)
	var timeout time.Duration
	if client != nil {
		timeout = client.Timeout
	}
	return p.doAICodexAccessRequest(aicodexModelClient(timeout), req, server, generation)
}
