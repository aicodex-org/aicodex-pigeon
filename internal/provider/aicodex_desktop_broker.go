package provider

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	aicodexDesktopBrokerRoot     = "/api/oauth/aicodex-admin/desktop-"
	aicodexDesktopBrokerCallback = "/oauth/aicodex-admin"
)

// The gateway chooses the registered desktop client and exchanges the code
// at the existing provider. Only its HTTPS issuer can renew that credential.
type aicodexDesktopBroker struct {
	Issuer   string `json:"issuer"`
	Token    string `json:"token_endpoint"`
	JWKS     string `json:"jwks_uri"`
	ClientID string `json:"client_id"`
}

func (c *aicodexDesktopBroker) validated() error {
	issuer, err := aicodexOAuthURL(c.Issuer)
	if err != nil || !aicodexTokenValue(c.ClientID) || len(c.ClientID) > 512 {
		return errors.New("invalid AICodex desktop identity configuration")
	}
	for _, raw := range []string{c.Token, c.JWKS} {
		endpoint, err := aicodexOAuthURL(raw)
		if err != nil || !SameOrigin(issuer.Scheme, issuer.Host, endpoint.Scheme, endpoint.Host) {
			return errors.New("an AICodex desktop identity endpoint is outside the configured issuer")
		}
	}
	return nil
}

// The existing desktop contract also recognizes the issuer origin and the
// application issuer named by its JWKS path. These aliases stay on the
// issuer origin checked in validated.
func (c *aicodexDesktopBroker) matchesIssuer(issuer string) bool {
	issuer = strings.TrimRight(issuer, "/")
	if issuer == strings.TrimRight(c.Issuer, "/") {
		return true
	}
	u, _ := url.Parse(c.JWKS)
	origin := u.Scheme + "://" + u.Host
	appIssuer := strings.TrimSuffix(u.Path, "/jwks")
	return issuer == origin || strings.HasPrefix(appIssuer, "/.well-known/") &&
		appIssuer != u.Path && appIssuer != "/.well-known/" && issuer == origin+appIssuer
}

func aicodexDesktopBrokerAuthorization(server, state string) (authorize string, callback *url.URL, err error) {
	base, err := NormalizeAICodexServer(server)
	if err != nil {
		return "", nil, err
	}
	if !aicodexTokenValue(state) || len(state) > 512 {
		return "", nil, errors.New("invalid AICodex desktop login state")
	}
	callback, err = aicodexOAuthURL(base + aicodexDesktopBrokerCallback)
	if err != nil {
		return "", nil, err
	}
	authorize = base + aicodexDesktopBrokerRoot + "authorize?" + url.Values{"state": {state}}.Encode()
	return authorize, callback, nil
}

func parseAICodexDesktopBrokerCallback(callback *url.URL, rawURL, state string) (code string, denied bool, err error) {
	const invalid = "The AICodex desktop sign-in response could not be verified."
	if callback == nil || len(rawURL) > 16<<10 || !aicodexTokenValue(state) || strings.ContainsAny(rawURL, "#\\") {
		return "", false, errors.New(invalid)
	}
	actual, err := url.Parse(rawURL)
	if err != nil || actual.User != nil || actual.Opaque != "" || actual.RawPath != "" ||
		!SameOrigin(callback.Scheme, callback.Host, actual.Scheme, actual.Host) || actual.Path != callback.Path {
		return "", false, errors.New(invalid)
	}
	query, err := url.ParseQuery(actual.RawQuery)
	if err != nil || len(query["state"]) != 1 ||
		subtle.ConstantTimeCompare([]byte(query.Get("state")), []byte(state)) != 1 {
		return "", false, errors.New(invalid)
	}
	if len(query["error"]) == 1 && query.Get("error") != "" && len(query["code"]) == 0 {
		return "", true, nil
	}
	code = query.Get("code")
	if len(query["code"]) != 1 || len(query["error"]) != 0 || len(code) > 8192 || !aicodexTokenValue(code) {
		return "", false, errors.New(invalid)
	}
	return code, false, nil
}

type aicodexDesktopBrokerReply struct {
	aicodexDesktopBroker
	aicodexOAuthTokens
	IssuerURL string `json:"issuer_url"`
	IDToken   string `json:"id_token"`
}

func (a *aicodexAuthManager) desktopBrokerExchange(ctx context.Context, server, code, state, callback string) (*aicodexDesktopBroker, aicodexOAuthTokens, aicodexPrincipal, error) {
	var zero aicodexOAuthTokens
	base, err := NormalizeAICodexServer(server)
	if err != nil {
		return nil, zero, aicodexPrincipal{}, err
	}
	if callback != base+aicodexDesktopBrokerCallback || !aicodexTokenValue(code) || len(code) > 8192 ||
		!aicodexTokenValue(state) || len(state) > 512 {
		return nil, zero, aicodexPrincipal{}, errors.New("invalid AICodex desktop exchange request")
	}
	body, err := json.Marshal(map[string]string{"code": code, "state": state, "callback_url": callback})
	if err != nil {
		return nil, zero, aicodexPrincipal{}, errors.New("invalid AICodex desktop exchange request")
	}
	var reply aicodexDesktopBrokerReply
	if err := a.request(ctx, http.MethodPost, base+aicodexDesktopBrokerRoot+"exchange", "application/json", string(body), "", "desktop token exchange", &reply); err != nil {
		return nil, zero, aicodexPrincipal{}, err
	}
	if reply.Issuer == "" {
		reply.Issuer = reply.IssuerURL
	}
	config := &reply.aicodexDesktopBroker
	if err := config.validated(); err != nil {
		return nil, zero, aicodexPrincipal{}, err
	}
	tokens := reply.aicodexOAuthTokens
	if err := prepareAICodexDesktopBrokerTokens(&tokens); err != nil {
		return nil, zero, aicodexPrincipal{}, err
	}
	if tokens.Refresh == "" {
		return nil, zero, aicodexPrincipal{}, errors.New("AICodex identity did not authorize a renewable desktop session")
	}
	keys, err := a.desktopBrokerKeys(ctx, config)
	if err != nil {
		return nil, zero, aicodexPrincipal{}, err
	}
	principal, err := keys.principal(config, tokens.Access, reply.IDToken)
	if err != nil {
		return nil, zero, aicodexPrincipal{}, err
	}
	return config, tokens, principal, nil
}

func (a *aicodexAuthManager) desktopBrokerRefresh(ctx context.Context, config *aicodexDesktopBroker, refresh string) (aicodexOAuthTokens, error) {
	var tokens aicodexOAuthTokens
	if config == nil || !aicodexTokenValue(refresh) {
		return tokens, ErrAICodexLoginRequired
	}
	if err := config.validated(); err != nil {
		return tokens, err
	}
	form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {config.ClientID}}
	if err := a.request(ctx, http.MethodPost, config.Token, "application/x-www-form-urlencoded", form.Encode(), "", "token exchange", &tokens); err != nil {
		return aicodexOAuthTokens{}, err
	}
	if err := prepareAICodexDesktopBrokerTokens(&tokens); err != nil {
		return aicodexOAuthTokens{}, err
	}
	// The caller quarantines this rotation until desktopBrokerPrincipal verifies
	// the new bearer signature and matches the previously authenticated account.
	return tokens, nil
}

func (a *aicodexAuthManager) desktopBrokerPrincipal(ctx context.Context, config *aicodexDesktopBroker, tokens aicodexOAuthTokens) (aicodexPrincipal, error) {
	keys, err := a.desktopBrokerKeys(ctx, config)
	if err != nil {
		return aicodexPrincipal{}, err
	}
	principal, err := keys.principal(config, tokens.Access, "")
	if err != nil {
		return aicodexPrincipal{}, ErrAICodexLoginRequired
	}
	return principal, nil
}

// Use the bearer expiry for refresh scheduling even when the issuer omits
// expires_in. This parse alone never makes a bearer usable.
func prepareAICodexDesktopBrokerTokens(tokens *aicodexOAuthTokens) error {
	if !strings.EqualFold(tokens.Type, "Bearer") || !aicodexTokenValue(tokens.Access) ||
		tokens.Refresh != "" && !aicodexTokenValue(tokens.Refresh) || tokens.ExpiresIn < 0 {
		return errors.New("AICodex identity returned an invalid desktop bearer")
	}
	_, claims, _, err := parseAICodexDesktopJWT(tokens.Access)
	if err != nil {
		return err
	}
	now := time.Now().Unix()
	if claims.Expires <= now || claims.Expires-now > int64((1<<63-1)/time.Second) {
		return errors.New("AICodex identity returned an invalid desktop bearer expiry")
	}
	ttl := claims.Expires - now
	if tokens.ExpiresIn == 0 || ttl < tokens.ExpiresIn {
		tokens.ExpiresIn = ttl
	}
	return nil
}
