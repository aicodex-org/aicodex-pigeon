package provider

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"strings"
	"time"
	"unicode"
)

type aicodexDesktopJWTHeader struct {
	Algorithm string   `json:"alg"`
	KeyID     string   `json:"kid"`
	Critical  []string `json:"crit"`
}

type aicodexDesktopJWTClaims struct {
	Issuer       string          `json:"iss"`
	Audience     json.RawMessage `json:"aud"`
	Client       string          `json:"azp"`
	Subject      string          `json:"sub"`
	Organization string          `json:"organization"`
	DisplayName  string          `json:"displayName"`
	Name         string          `json:"name"`
	Scope        json.RawMessage `json:"scope"`
	TokenType    string          `json:"tokenType"`
	Expires      int64           `json:"exp"`
	Issued       int64           `json:"iat"`
	NotBefore    int64           `json:"nbf"`
}

type aicodexDesktopJWKS struct {
	Keys []aicodexDesktopJWK `json:"keys"`
}

type aicodexDesktopJWK struct {
	ID        string `json:"kid"`
	Algorithm string `json:"alg"`
	Type      string `json:"kty"`
	Use       string `json:"use"`
	Modulus   string `json:"n"`
	Exponent  string `json:"e"`
}

func (a *aicodexAuthManager) desktopBrokerKeys(ctx context.Context, config *aicodexDesktopBroker) (aicodexDesktopJWKS, error) {
	var keys aicodexDesktopJWKS
	if config == nil {
		return keys, ErrAICodexLoginRequired
	}
	if err := config.validated(); err != nil {
		return keys, err
	}
	err := a.request(ctx, http.MethodGet, config.JWKS, "", "", "", "desktop signing keys", &keys)
	if err == nil && len(keys.Keys) == 0 {
		err = errors.New("AICodex desktop identity did not publish any signing keys")
	}
	return keys, err
}

func (keys aicodexDesktopJWKS) principal(config *aicodexDesktopBroker, bearer, idToken string) (aicodexPrincipal, error) {
	access, err := keys.verify(config, bearer)
	if err != nil {
		return aicodexPrincipal{}, err
	}
	if access.TokenType != "" && !strings.EqualFold(access.TokenType, "access-token") ||
		!aicodexDesktopClaimContains(access.Scope, "aicodex.gateway", true) {
		return aicodexPrincipal{}, errors.New("AICodex desktop identity did not authorize this bearer for the model gateway")
	}
	if idToken != "" {
		identity, err := keys.verify(config, idToken)
		if err != nil {
			return aicodexPrincipal{}, err
		}
		if identity.Subject != access.Subject || identity.Organization != "" && identity.Organization != access.Organization {
			return aicodexPrincipal{}, errors.New("AICodex desktop identity did not match its gateway bearer")
		}
		if access.DisplayName == "" {
			access.DisplayName = identity.DisplayName
		}
	}
	for _, display := range []string{access.DisplayName, access.Name, access.Subject} {
		if display != "" && validAICodexDesktopIdentity(display) {
			access.DisplayName = display
			break
		}
	}
	// Scope catalog and refresh to both signed fields. A refresh that changes
	// organization cannot make the previously authorized account's models live.
	bound, err := json.Marshal([2]string{access.Organization, access.Subject})
	if err != nil {
		return aicodexPrincipal{}, errors.New("AICodex desktop identity could not be recorded")
	}
	return aicodexPrincipal{Subject: string(bound), DisplayName: access.DisplayName}, nil
}

func (keys aicodexDesktopJWKS) verify(config *aicodexDesktopBroker, token string) (aicodexDesktopJWTClaims, error) {
	header, claims, parts, err := parseAICodexDesktopJWT(token)
	if err != nil {
		return claims, err
	}
	key, err := keys.key(header.KeyID)
	if err != nil {
		return claims, err
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return claims, errors.New("AICodex desktop identity returned an invalid JWT signature")
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], signature) != nil {
		return claims, errors.New("AICodex desktop JWT signature did not match its issuer")
	}
	now := time.Now().Unix()
	if !config.matchesIssuer(claims.Issuer) || !aicodexDesktopClaimContains(claims.Audience, config.ClientID, false) ||
		claims.Client != "" && claims.Client != config.ClientID || strings.TrimSpace(claims.Subject) == "" ||
		!validAICodexDesktopIdentity(claims.Subject) || !validAICodexDesktopIdentity(claims.Organization) ||
		claims.Expires <= now || claims.Issued > now+60 || claims.NotBefore > now+60 {
		return claims, errors.New("AICodex desktop JWT did not match the issuer, client, or account")
	}
	return claims, nil
}

func parseAICodexDesktopJWT(token string) (aicodexDesktopJWTHeader, aicodexDesktopJWTClaims, []string, error) {
	var header aicodexDesktopJWTHeader
	var claims aicodexDesktopJWTClaims
	parts := strings.Split(token, ".")
	if len(token) > aicodexRequestLimit || len(parts) != 3 ||
		!decodeAICodexDesktopJWTPart(parts[0], &header) || !decodeAICodexDesktopJWTPart(parts[1], &claims) ||
		header.Algorithm != "RS256" || len(header.Critical) != 0 {
		return header, claims, nil, errors.New("AICodex desktop identity returned an invalid JWT")
	}
	return header, claims, parts, nil
}

func decodeAICodexDesktopJWTPart(part string, result any) bool {
	decoded, err := base64.RawURLEncoding.DecodeString(part)
	return err == nil && json.Unmarshal(decoded, result) == nil
}

func (keys aicodexDesktopJWKS) key(id string) (*rsa.PublicKey, error) {
	var selected *aicodexDesktopJWK
	for i := range keys.Keys {
		item := &keys.Keys[i]
		if id != "" && item.ID != id || item.Type != "RSA" ||
			item.Algorithm != "" && item.Algorithm != "RS256" || item.Use != "" && item.Use != "sig" {
			continue
		}
		if selected != nil {
			return nil, errors.New("AICodex desktop JWT has an ambiguous signing key")
		}
		selected = item
	}
	if selected == nil {
		return nil, errors.New("AICodex desktop JWT has no matching signing key")
	}
	modulus, modErr := base64.RawURLEncoding.DecodeString(selected.Modulus)
	exponent, expErr := base64.RawURLEncoding.DecodeString(selected.Exponent)
	if modErr != nil || expErr != nil || len(exponent) == 0 || len(exponent) > 4 || len(modulus) > 1024 {
		return nil, errors.New("AICodex desktop JWT has an invalid signing key")
	}
	n := new(big.Int).SetBytes(modulus)
	e := new(big.Int).SetBytes(exponent).Int64()
	if n.BitLen() < 2048 || n.Bit(0) != 1 || e < 3 || e > 1<<31-1 || e%2 == 0 {
		return nil, errors.New("AICodex desktop JWT has an invalid signing key")
	}
	return &rsa.PublicKey{N: n, E: int(e)}, nil
}

func validAICodexDesktopIdentity(value string) bool {
	return len(value) <= 512 && !strings.ContainsFunc(value, unicode.IsControl)
}

func aicodexDesktopClaimContains(claim json.RawMessage, wanted string, scope bool) bool {
	var single string
	if json.Unmarshal(claim, &single) == nil {
		if !scope {
			return single == wanted
		}
		for _, item := range strings.FieldsFunc(single, func(r rune) bool { return unicode.IsSpace(r) || r == ',' }) {
			if item == wanted {
				return true
			}
		}
		return false
	}
	var many []string
	if json.Unmarshal(claim, &many) == nil {
		for _, item := range many {
			if item == wanted {
				return true
			}
		}
	}
	return false
}
