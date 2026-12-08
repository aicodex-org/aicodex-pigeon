package provider

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestAICodexDesktopBrokerCallbackBindsGatewayAndState(t *testing.T) {
	authorize, callback, err := aicodexDesktopBrokerAuthorization("https://gw.example.test/tenant", "one-use-state")
	if err != nil {
		t.Fatal(err)
	}
	if authorize != "https://gw.example.test/tenant/api/oauth/aicodex-admin/desktop-authorize?state=one-use-state" {
		t.Fatal("authorize did not use the gateway's desktop endpoint")
	}
	if callback.String() != "https://gw.example.test/tenant/oauth/aicodex-admin" {
		t.Fatal("callback did not retain the gateway's deployment prefix")
	}
	code, denied, err := parseAICodexDesktopBrokerCallback(callback, callback.String()+"?state=one-use-state&code=auth-code", "one-use-state")
	if err != nil || code != "auth-code" || denied {
		t.Fatalf("matching callback was refused: %v", err)
	}
	_, denied, err = parseAICodexDesktopBrokerCallback(callback, callback.String()+"?state=one-use-state&error=access_denied", "one-use-state")
	if err != nil || !denied {
		t.Fatalf("valid cancellation was not distinguished from an invalid callback: %v", err)
	}
	for _, tc := range []struct{ name, callback string }{
		{"other origin", "https://different.example.test/tenant/oauth/aicodex-admin?state=one-use-state&code=auth-code"},
		{"other prefix", "https://gw.example.test/oauth/aicodex-admin?state=one-use-state&code=auth-code"},
		{"encoded path", "https://gw.example.test/tenant/oauth/%61icodex-admin?state=one-use-state&code=auth-code"},
		{"ambiguous state", callback.String() + "?state=one-use-state&state=other&code=auth-code"},
		{"incorrect state", callback.String() + "?state=other&code=auth-code"},
		{"ambiguous result", callback.String() + "?state=one-use-state&code=auth-code&error=access_denied"},
		{"fragment", callback.String() + "?state=one-use-state&code=auth-code#fragment"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := parseAICodexDesktopBrokerCallback(callback, tc.callback, "one-use-state"); err == nil {
				t.Fatal("invalid desktop callback was accepted")
			}
		})
	}
}

func TestAICodexDesktopBrokerKeepsCustomerGatewaysSeparate(t *testing.T) {
	const state = "attempt-state"
	const callbackQuery = "?state=attempt-state&code=callback-code"
	gateways := []struct{ input, base, observedCallbackBase string }{
		{" https://Gateway.Alpha.Example:443/v1/ ", "https://gateway.alpha.example", "https://gateway.alpha.example:443"},
		{"https://gateway.beta.example:8443/customer/deployment/v1", "https://gateway.beta.example:8443/customer/deployment", "https://gateway.beta.example:8443/customer/deployment"},
	}
	for i, gateway := range gateways {
		t.Run(gateway.base, func(t *testing.T) {
			other := gateways[1-i]
			authorize, callback, err := aicodexDesktopBrokerAuthorization(gateway.input, state)
			if err != nil {
				t.Fatal(err)
			}
			const authorizeSuffix = "/api/oauth/aicodex-admin/desktop-authorize?state=attempt-state"
			const callbackSuffix = "/oauth/aicodex-admin"
			const exchangeSuffix = "/api/oauth/aicodex-admin/desktop-exchange"
			if authorize != gateway.base+authorizeSuffix || callback.String() != gateway.base+callbackSuffix {
				t.Fatalf("authorize and callback did not use the selected gateway: %q %q", authorize, callback)
			}
			code, denied, err := parseAICodexDesktopBrokerCallback(callback, gateway.observedCallbackBase+callbackSuffix+callbackQuery, state)
			if err != nil || denied || code != "callback-code" {
				t.Fatalf("callback on the selected gateway was refused: %v", err)
			}
			otherCallback := other.base + callbackSuffix
			if _, _, err := parseAICodexDesktopBrokerCallback(callback, otherCallback+callbackQuery, state); err == nil {
				t.Fatal("another customer's callback was accepted with the same state")
			}
			if i == 1 {
				wrongPort := "https://gateway.beta.example:9443/customer/deployment" + callbackSuffix + callbackQuery
				if _, _, err := parseAICodexDesktopBrokerCallback(callback, wrongPort, state); err == nil {
					t.Fatal("callback on another port was accepted")
				}
			}

			calls := 0
			manager := newAICodexAuthManager(nil, &http.Client{Transport: aicodexDesktopBrokerTransport(func(request *http.Request) (*http.Response, error) {
				calls++
				var body map[string]string
				if request.Method != http.MethodPost || request.URL.String() != gateway.base+exchangeSuffix ||
					json.NewDecoder(request.Body).Decode(&body) != nil || body["callback_url"] != gateway.base+callbackSuffix ||
					body["code"] != "callback-code" || body["state"] != state {
					t.Fatal("desktop exchange did not use the same selected gateway and callback")
				}
				return &http.Response{StatusCode: http.StatusForbidden, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
			})}, nil)
			if _, _, _, err := manager.desktopBrokerExchange(t.Context(), gateway.input, code, state, otherCallback); err == nil || calls != 0 {
				t.Fatal("another customer's callback reached the exchange transport")
			}
			if _, _, _, err := manager.desktopBrokerExchange(t.Context(), gateway.input, code, state, callback.String()); err == nil || calls != 1 {
				t.Fatal("the selected exchange endpoint was not reached exactly once")
			}
		})
	}
	for _, invalid := range []string{
		"http://gateway.alpha.example", "https://user@gateway.alpha.example", "https://gateway.beta.example:0",
		"https://gateway.beta.example/deployment?mode=other", "https://gateway.beta.example/deployment#other",
		"https://gateway.beta.example/customer/../deployment", "https://gateway.beta.example/customer%2Fdeployment",
		"https://127.0.0.1:8443",
	} {
		t.Run(invalid, func(t *testing.T) {
			if _, _, err := aicodexDesktopBrokerAuthorization(invalid, state); err == nil {
				t.Fatal("an unsupported customer gateway URL was accepted")
			}
		})
	}
}

type aicodexDesktopBrokerTransport func(*http.Request) (*http.Response, error)

func (f aicodexDesktopBrokerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestAICodexDesktopBrokerExchangesAndRenewsVerifiedBearer(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	const issuer = "https://identity.example.test"
	const appIssuer = issuer + "/.well-known/registered-app"
	const gateway = "https://gw.example.test/tenant"
	const callback = gateway + "/oauth/aicodex-admin"
	const client = "configured-desktop-client"
	claims := map[string]any{
		"iss": appIssuer, "aud": []string{client}, "azp": client, "sub": "account-id",
		"displayName": "Test user", "organization": "team-a", "scope": "openid aicodex.gateway",
		"tokenType": "access-token", "exp": time.Now().Add(time.Hour).Unix(),
	}
	bearer := signAICodexDesktopBrokerTestJWT(t, key, claims)
	claims["iss"] = issuer
	claims["tokenType"] = "id-token"
	idToken := signAICodexDesktopBrokerTestJWT(t, key, claims)
	claims["iss"] = appIssuer
	claims["tokenType"] = "access-token"
	claims["organization"] = "team-b"
	otherAccount := signAICodexDesktopBrokerTestJWT(t, key, claims)
	claims["organization"] = "team-a"
	claims["scope"] = []string{"openid", "profile"}
	missingScope := signAICodexDesktopBrokerTestJWT(t, key, claims)
	claims["scope"] = []string{"openid", "aicodex.gateway"}
	claims["iss"] = issuer + "/unrelated-app"
	wrongIssuer := signAICodexDesktopBrokerTestJWT(t, key, claims)
	keys := aicodexDesktopJWKS{Keys: []aicodexDesktopJWK{{
		ID: "active", Type: "RSA", Use: "sig", Algorithm: "RS256",
		Modulus:  base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
		Exponent: base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
	}}}
	var exchangeCalls, refreshCalls int
	expectedState := "one-use-state"
	bearerForRefresh := bearer
	store := &aicodexMemoryStore{}
	manager := newAICodexAuthManager(store, &http.Client{Transport: aicodexDesktopBrokerTransport(func(request *http.Request) (*http.Response, error) {
		var response any
		switch request.URL.String() {
		case gateway + "/api/oauth/aicodex-admin/desktop-exchange":
			exchangeCalls++
			var body map[string]string
			if request.Method != http.MethodPost || json.NewDecoder(request.Body).Decode(&body) != nil ||
				body["code"] != "code-here" || body["state"] != expectedState || body["callback_url"] != callback || len(body) != 3 {
				t.Fatal("the exchange did not use the gateway's desktop broker request contract")
			}
			response = map[string]any{
				"issuer": issuer, "token_endpoint": issuer + "/token", "jwks_uri": appIssuer + "/jwks", "client_id": client,
				"access_token": bearer, "id_token": idToken, "refresh_token": "refresh-before-renewal", "token_type": "Bearer",
			}
		case issuer + "/token":
			refreshCalls++
			if request.Method != http.MethodPost || request.ParseForm() != nil ||
				request.Form.Get("grant_type") != "refresh_token" || request.Form.Get("client_id") != client ||
				request.Form.Get("refresh_token") != "refresh-before-renewal" || len(request.Form) != 3 || request.Header.Get("Authorization") != "" {
				t.Fatal("the renewal did not use the issuer's configured public desktop refresh contract")
			}
			response = map[string]any{"access_token": bearerForRefresh, "token_type": "Bearer", "expires_in": 3600}
		case appIssuer + "/jwks":
			if request.Method != http.MethodGet || request.Header.Get("Authorization") != "" {
				t.Fatal("the signing key request sent credentials")
			}
			response = keys
		default:
			t.Fatal("an unexpected endpoint received the request")
		}
		data, err := json.Marshal(response)
		if err != nil {
			t.Fatal(err)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(string(data)))}, nil
	})}, nil)
	ctx := context.Background()
	config, tokens, principal, err := manager.desktopBrokerExchange(ctx, gateway, "code-here", "one-use-state", callback)
	if err != nil || exchangeCalls != 1 || principal.DisplayName != "Test user" || tokens.ExpiresIn <= 0 || tokens.ExpiresIn > 3600 {
		t.Fatalf("expected a verified account and signed bearer expiry: %v", err)
	}
	if _, _, _, err := manager.desktopBrokerExchange(ctx, gateway, "code-here", "one-use-state", issuer+"/oauth/aicodex-admin"); err == nil || exchangeCalls != 1 {
		t.Fatal("wrong-origin callback reached the desktop exchange endpoint")
	}
	refreshed, err := manager.desktopBrokerRefresh(ctx, config, tokens.Refresh)
	if err != nil || refreshCalls != 1 || refreshed.Refresh != "" {
		t.Fatalf("renewal with an unchanged refresh credential failed: %v", err)
	}
	revalidated, err := manager.desktopBrokerPrincipal(ctx, config, refreshed)
	if err != nil || revalidated != principal {
		t.Fatalf("renewal did not resolve the original verified account: %v", err)
	}
	for _, tc := range []struct{ name, access string }{
		{"wrong signature", bearer[:strings.LastIndexByte(bearer, '.')+1] + "AA"},
		{"missing gateway scope", missingScope},
		{"unrelated application issuer", wrongIssuer},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := manager.desktopBrokerPrincipal(ctx, config, aicodexOAuthTokens{Access: tc.access}); err == nil {
				t.Fatal("the runtime bearer was accepted without a valid signature and gateway scope")
			}
		})
	}
	bearerForRefresh = otherAccount
	changed, err := manager.desktopBrokerRefresh(ctx, config, tokens.Refresh)
	if err != nil {
		t.Fatal(err)
	}
	bound, err := manager.desktopBrokerPrincipal(ctx, config, changed)
	if err != nil || bound.Subject == principal.Subject {
		t.Fatalf("a different organization preserved the original account binding: %v", err)
	}
	config.Token = "https://elsewhere.example.test/token"
	if _, err := manager.desktopBrokerRefresh(ctx, config, tokens.Refresh); err == nil || refreshCalls != 2 {
		t.Fatal("renewal sent a refresh credential outside its configured issuer")
	}

	started, err := manager.startBroker(ctx, gateway)
	if err != nil || started.CallbackURL != callback {
		t.Fatalf("starting desktop sign-in: %v", err)
	}
	authorize, err := url.Parse(started.URL)
	if err != nil {
		t.Fatal(err)
	}
	expectedState = authorize.Query().Get("state")
	completedURL := started.CallbackURL + "?" + url.Values{"state": {expectedState}, "code": {"code-here"}}.Encode()
	manager.brokerCallback(started.ID, completedURL)
	manager.brokerCallback(started.ID, completedURL)
	status, found := manager.status(started.ID)
	if !found || status.State != "done" || exchangeCalls != 2 {
		t.Fatalf("the native callback must finish and exchange only once: state=%s, calls=%d, error=%s", status.State, exchangeCalls, status.Error)
	}
	saved, err := store.load()
	if err != nil || saved == nil || saved.Desktop == nil || saved.Principal != principal {
		t.Fatalf("the completed native login did not save the verified session: %v", err)
	}
}

func signAICodexDesktopBrokerTestJWT(t *testing.T, key *rsa.PrivateKey, claims map[string]any) string {
	t.Helper()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","kid":"active"}`))
	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	unsigned := header + "." + base64.RawURLEncoding.EncodeToString(payload)
	digest := sha256.Sum256([]byte(unsigned))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return unsigned + "." + base64.RawURLEncoding.EncodeToString(signature)
}
