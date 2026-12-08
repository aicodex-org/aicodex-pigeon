package gui

import "testing"

func TestAICodexBrokerCallbackMatchesOnlyConfiguredOriginAndPath(t *testing.T) {
	expected := aicodexBrokerHTTPSURL("https://gateway.example.com/prefix/oauth/aicodex-admin")
	for _, tc := range []struct {
		name string
		url  string
		want bool
	}{
		{"exact callback", "https://gateway.example.com/prefix/oauth/aicodex-admin?code=x&state=y", true},
		{"default port", "https://GATEWAY.EXAMPLE.COM:443/prefix/oauth/aicodex-admin?error=access_denied", true},
		{"different port", "https://gateway.example.com:444/prefix/oauth/aicodex-admin?code=x", false},
		{"wrong host", "https://gateway.example.com.invalid/prefix/oauth/aicodex-admin?code=x", false},
		{"username", "https://test@gateway.example.com/prefix/oauth/aicodex-admin?code=x", false},
		{"non HTTPS", "http://gateway.example.com/prefix/oauth/aicodex-admin?code=x", false},
		{"wrong prefix", "https://gateway.example.com/oauth/aicodex-admin?code=x", false},
		{"encoded path", "https://gateway.example.com/prefix/oauth/%61icodex-admin?code=x", false},
		{"intercept invalid fragment for validation", "https://gateway.example.com/prefix/oauth/aicodex-admin?code=x#invalid", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if actual := matchesAICodexBrokerCallback(tc.url, expected); actual != tc.want {
				t.Errorf("callback match = %t, want %t", actual, tc.want)
			}
		})
	}
}

func TestAICodexBrokerCallbackMatchesEachCustomerGateway(t *testing.T) {
	for _, tc := range []struct {
		name     string
		expected string
		actual   string
		want     bool
	}{
		{"customer A", "https://a.gateway.example/oauth/aicodex-admin", "https://a.gateway.example/oauth/aicodex-admin?code=x", true},
		{"customer B", "https://b.gateway.example:9443/tenant-b/oauth/aicodex-admin", "https://b.gateway.example:9443/tenant-b/oauth/aicodex-admin?code=x", true},
		{"sibling domain", "https://b.gateway.example:9443/tenant-b/oauth/aicodex-admin", "https://a.gateway.example:9443/tenant-b/oauth/aicodex-admin?code=x", false},
		{"cross customer domain", "https://b.gateway.example:9443/tenant-b/oauth/aicodex-admin", "https://api.other.example:9443/tenant-b/oauth/aicodex-admin?code=x", false},
		{"different deployment prefix", "https://b.gateway.example:9443/tenant-b/oauth/aicodex-admin", "https://b.gateway.example:9443/tenant-a/oauth/aicodex-admin?code=x", false},
		{"different custom port", "https://b.gateway.example:9443/tenant-b/oauth/aicodex-admin", "https://b.gateway.example:8443/tenant-b/oauth/aicodex-admin?code=x", false},
		{"missing custom port", "https://b.gateway.example:9443/tenant-b/oauth/aicodex-admin", "https://b.gateway.example/tenant-b/oauth/aicodex-admin?code=x", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if actual := matchesAICodexBrokerCallback(tc.actual, aicodexBrokerHTTPSURL(tc.expected)); actual != tc.want {
				t.Errorf("callback match = %t, want %t", actual, tc.want)
			}
		})
	}
}
