package provider

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
)

const (
	aicodexClientID     = "aicodex-pigeon"
	aicodexCallbackPath = "/oauth/aicodex-pigeon"
	aicodexOIDCRoot     = "/api/v2/auth/oidc/pigeon"
	aicodexAudience     = "urn:aicodex:resource:gateway"
	aicodexDiscovery    = "identity configuration"
	aicodexRequestLimit = 64 << 10
	aicodexHTTPTimeout  = 20 * time.Second
)

type aicodexOAuthConfig struct {
	Issuer    string `json:"issuer"`
	Authorize string `json:"authorization_endpoint"`
	Token     string `json:"token_endpoint"`
	ClientID  string `json:"client_id"`
	Scope     string `json:"scope"`
	Resource  string `json:"resource"`
}

// validated binds both discovery endpoints to the advertised HTTPS issuer.
// The selected HTTPS gateway is the authority for the issuer, and an OAuth
// exchange must never follow a redirect to another endpoint.
func (c aicodexOAuthConfig) validated() error {
	issuer, err := aicodexOAuthURL(c.Issuer)
	if err != nil || c.ClientID != aicodexClientID || c.Resource != aicodexAudience {
		return errors.New("invalid AICodex gateway identity configuration")
	}
	scope := strings.Fields(c.Scope)
	requiredScopes := [...]string{"openid", "profile", "offline_access", "aicodex.gateway"}
	if len(scope) != len(requiredScopes) {
		return errors.New("AICodex Gateway returned unsupported sign-in scopes")
	}
	for _, required := range requiredScopes {
		if !slices.Contains(scope, required) {
			return errors.New("AICodex Gateway returned unsupported sign-in scopes")
		}
	}
	for _, endpoint := range []string{c.Authorize, c.Token} {
		u, err := aicodexOAuthURL(endpoint)
		if err != nil || !SameOrigin("https", issuer.Host, u.Scheme, u.Host) {
			return errors.New("an AICodex identity endpoint is outside the configured issuer")
		}
	}
	return nil
}

func aicodexOAuthURL(value string) (*url.URL, error) {
	u, err := url.Parse(value)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Opaque != "" || u.RawPath != "" ||
		u.Fragment != "" || u.RawQuery != "" || u.ForceQuery || strings.ContainsAny(value, "#\\") {
		return nil, errors.New("AICodex identity requires an HTTPS endpoint")
	}
	if _, err := NormalizeAICodexServer("https://" + u.Host); err != nil {
		return nil, errors.New("AICodex identity endpoint is not a supported server")
	}
	return u, nil
}

func (c aicodexOAuthConfig) authorizationURL(redirect, state, nonce, verifier string) string {
	digest := sha256.Sum256([]byte(verifier))
	return c.Authorize + "?" + url.Values{
		"client_id":             {c.ClientID},
		"response_type":         {"code"},
		"redirect_uri":          {redirect},
		"scope":                 {c.Scope},
		"resource":              {c.Resource},
		"state":                 {state},
		"nonce":                 {nonce},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(digest[:])},
		"code_challenge_method": {"S256"},
	}.Encode()
}

type aicodexOAuthTokens struct {
	Access    string `json:"access_token"`
	Refresh   string `json:"refresh_token"`
	Type      string `json:"token_type"`
	ExpiresIn int64  `json:"expires_in"`
}

type aicodexPrincipal struct {
	Subject     string `json:"subject"`
	DisplayName string `json:"display_name"`
}

type aicodexProtocolError struct {
	stage  string
	status int
}

func (e aicodexProtocolError) Error() string {
	return fmt.Sprintf("AICodex gateway %s failed (HTTP %d)", e.stage, e.status)
}

// aicodexRequest deliberately excludes response bodies and raw transport
// errors from diagnostics. OAuth error descriptions can reflect credentials.
func (a *aicodexAuthManager) request(ctx context.Context, method, endpoint, contentType, body, bearer, stage string, result any) error {
	req, err := http.NewRequestWithContext(ctx, method, endpoint, strings.NewReader(body))
	if err != nil {
		return fmt.Errorf("invalid AICodex gateway %s request", stage)
	}
	req.Header.Set("Accept", "application/json")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}

	resp, err := a.client.Do(req)
	if err != nil {
		if canceled := ctx.Err(); canceled != nil {
			return canceled
		}
		return fmt.Errorf("AICodex gateway %s is unavailable", stage)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, aicodexRequestLimit+1))
	if err != nil || len(data) > aicodexRequestLimit {
		return fmt.Errorf("invalid AICodex gateway %s response", stage)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if stage == aicodexDiscovery {
			switch resp.StatusCode {
			case http.StatusNotFound:
				return errors.New("This server has no AICodex Gateway sign-in endpoint. Ask your gateway administrator to check the version and routing.")
			case http.StatusServiceUnavailable:
				var failure struct {
					Code string `json:"code"`
				}
				if json.Unmarshal(data, &failure) == nil && failure.Code == "pigeon_oidc_disabled" {
					return errors.New("AICodex Gateway sign-in is disabled. Ask your gateway administrator to enable it.")
				}
				return errors.New("AICodex Gateway sign-in configuration is unavailable. Ask your gateway administrator to check the identity center.")
			}
		}
		if stage == "token exchange" && resp.StatusCode == http.StatusBadRequest {
			var failure struct {
				Code string `json:"error"`
			}
			if json.Unmarshal(data, &failure) == nil && failure.Code == "invalid_grant" {
				return ErrAICodexLoginRequired
			}
		}
		return aicodexProtocolError{stage: stage, status: resp.StatusCode}
	}
	if json.Unmarshal(data, result) != nil {
		return fmt.Errorf("invalid AICodex gateway %s response", stage)
	}
	return nil
}

func (a *aicodexAuthManager) discover(ctx context.Context, server string) (aicodexOAuthConfig, error) {
	var config aicodexOAuthConfig
	err := a.request(ctx, http.MethodGet, server+aicodexOIDCRoot+"/configuration", "", "", "", aicodexDiscovery, &config)
	if err != nil {
		return aicodexOAuthConfig{}, err
	}
	return config, config.validated()
}

func (a *aicodexAuthManager) token(ctx context.Context, config aicodexOAuthConfig, form url.Values) (aicodexOAuthTokens, error) {
	form.Set("client_id", config.ClientID)
	form.Set("resource", config.Resource)
	var tokens aicodexOAuthTokens
	err := a.request(ctx, http.MethodPost, config.Token, "application/x-www-form-urlencoded", form.Encode(), "", "token exchange", &tokens)
	if err != nil {
		return aicodexOAuthTokens{}, err
	}
	if !strings.EqualFold(tokens.Type, "Bearer") || !aicodexTokenValue(tokens.Access) ||
		tokens.Refresh != "" && !aicodexTokenValue(tokens.Refresh) || tokens.ExpiresIn <= 0 || tokens.ExpiresIn > 86400 {
		return aicodexOAuthTokens{}, errors.New("AICodex identity returned an invalid runtime token")
	}
	return tokens, nil
}

func aicodexTokenValue(token string) bool {
	return token != "" && !strings.ContainsFunc(token, func(r rune) bool {
		return r > unicode.MaxASCII || unicode.IsControl(r) || unicode.IsSpace(r)
	})
}

func (a *aicodexAuthManager) identify(ctx context.Context, server, token string) (aicodexPrincipal, error) {
	var principal aicodexPrincipal
	err := a.request(ctx, http.MethodPost, server+aicodexOIDCRoot+"/bootstrap", "application/json", "{}", token, "account verification", &principal)
	if err != nil {
		return aicodexPrincipal{}, err
	}
	if principal.Subject == "" || len(principal.Subject) > 512 || strings.ContainsFunc(principal.Subject, unicode.IsControl) {
		return aicodexPrincipal{}, errors.New("AICodex gateway returned an invalid account identity")
	}
	if len(principal.DisplayName) > 512 || strings.ContainsFunc(principal.DisplayName, unicode.IsControl) {
		principal.DisplayName = ""
	}
	return principal, nil
}
