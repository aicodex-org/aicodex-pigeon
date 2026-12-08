package gui

import (
	"net/url"
	"strings"
)

func aicodexBrokerHTTPSURL(raw string) *url.URL {
	if len(raw) > 32*1024 || strings.Contains(raw, "#") {
		return nil
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.User != nil || parsed.Opaque != "" {
		return nil
	}
	return parsed
}

func aicodexBrokerPort(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	return "443"
}

func sameAICodexBrokerOrigin(left, right *url.URL) bool {
	return left != nil && right != nil && strings.EqualFold(left.Hostname(), right.Hostname()) &&
		aicodexBrokerPort(left) == aicodexBrokerPort(right)
}

func matchesAICodexBrokerCallback(raw string, expected *url.URL) bool {
	// Always intercept the callback destination. The exchange layer rejects
	// invalid callback payloads, including fragments.
	destination, _, _ := strings.Cut(raw, "#")
	actual := aicodexBrokerHTTPSURL(destination)
	return sameAICodexBrokerOrigin(actual, expected) && actual.EscapedPath() == expected.EscapedPath()
}
