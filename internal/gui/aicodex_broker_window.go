package gui

import (
	"errors"
	"net/url"
	"strings"
)

var errAICodexBrokerWindow = errors.New("Could not open the AICodex sign-in window.")

type aicodexBrokerWindowCallbacks struct {
	expected   *url.URL
	onCallback func(string)
	onClose    func()
}

func newAICodexBrokerWindowCallbacks(id, startURL, callbackURL string, onCallback func(string), onClose func()) (aicodexBrokerWindowCallbacks, error) {
	if id == "" || strings.ContainsRune(id, '\x00') || onCallback == nil || onClose == nil {
		return aicodexBrokerWindowCallbacks{}, errors.New("invalid AICodex authorization window request")
	}
	start, expected := aicodexBrokerHTTPSURL(startURL), aicodexBrokerHTTPSURL(callbackURL)
	if sameAICodexBrokerOrigin(start, expected) && expected.RawQuery == "" && !expected.ForceQuery {
		base, authorize := strings.CutSuffix(start.EscapedPath(), "/api/oauth/aicodex-admin/desktop-authorize")
		prefix, callback := strings.CutSuffix(expected.EscapedPath(), "/oauth/aicodex-admin")
		if authorize && callback && base == prefix {
			return aicodexBrokerWindowCallbacks{expected, onCallback, onClose}, nil
		}
	}
	return aicodexBrokerWindowCallbacks{}, errors.New("invalid AICodex authorization window URL")
}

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

// A callback in a subframe cannot finish sign-in or load the gateway's
// callback page. An ordinary identity-provider subframe may bootstrap blank.
func (c aicodexBrokerWindowCallbacks) navigationPolicy(raw string, mainFrame bool) (allow, complete bool) {
	if matchesAICodexBrokerCallback(raw, c.expected) {
		return false, mainFrame
	}
	destination, _, _ := strings.Cut(raw, "#")
	return aicodexBrokerHTTPSURL(destination) != nil || !mainFrame && raw == "about:blank", false
}
