package agent

import (
	"bytes"
	"net"
	"net/url"
	"path/filepath"
	"strings"

	"github.com/yetone/magpie/internal/filememo"
	"github.com/yetone/magpie/internal/gateway"
	"github.com/yetone/magpie/internal/lazyre"
)

const beforePigeon = ".before-pigeon"

var agentConfigURL = lazyre.New(`(?i)https?://[^\s"'\\<>]+`)

// The providers and protocol names shared with Magpie are not ownership
// markers. The old default endpoint and Magpie's generated notes identify
// its wiring without opening its state or probing its gateway.
type magpieWiring struct {
	urls       []string
	marked     bool
	providerID bool
}

func readMagpieWiring(b []byte) (magpieWiring, error) {
	w := magpieWiring{
		marked: bytes.Contains(b, []byte("Disconnect in magpie or `magpie uninstall` undoes it")) ||
			bytes.Contains(b, []byte("for Codex threads started on magpie; unused while model_provider doesn't name magpie")),
		providerID: bytes.Contains(b, []byte(`"magpie"`)) || bytes.Contains(b, []byte("[model_providers.magpie]")),
	}
	for _, v := range agentConfigURL.FindAll(b, -1) {
		n := strings.TrimRight(string(v), ",);}")
		u, err := url.Parse(n)
		if err == nil && u.User == nil && u.Port() != "" {
			w.urls = append(w.urls, u.Host)
		}
		// A local relay can keep the complete gateway URL in its own path.
		if next := embeddedAgentURL(n); next != nil {
			w.urls = append(w.urls, next.Host)
		}
	}
	return w, nil
}

func embeddedAgentURL(raw string) *url.URL {
	if i := strings.LastIndex(raw, "/http"); i >= 0 {
		if u, err := url.Parse(raw[i+1:]); err == nil && u.User == nil && u.Port() != "" {
			return u
		}
	}
	return nil
}

func magpieConfig(path string) bool {
	if path == "" {
		return false
	}
	w, err := filememo.ReadNow("magpie-wiring", path, readMagpieWiring)
	if err != nil {
		return false
	}
	own := false
	for _, addr := range w.urls {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			continue
		}
		if port == "3425" && (magpieLoopback(host) || w.marked || w.providerID) {
			return true
		}
		for _, base := range []string{gateway.URL(), gateway.SavedURL()} {
			if u, err := url.Parse(base); err == nil && u.Port() == port &&
				(strings.EqualFold(u.Hostname(), host) || magpieLoopback(u.Hostname()) && magpieLoopback(host)) {
				own = true
			}
		}
	}
	return w.marked && !own
}

func magpieLoopback(host string) bool {
	return strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()
}

// ManagedByMagpie reports whether the upstream app owns a known route in
// the agent's configuration. Several agents keep the provider separately
// from the file that holds their selected model.
func (a *Agent) ManagedByMagpie() bool {
	if buddyDesktop(a.ID) {
		if wiring, err := a.workbuddyMagpieWiring(); err == nil {
			return wiring.owned
		}
	}
	if magpieConfig(a.Path) || a.magpieConflict != nil && a.magpieConflict() {
		return true
	}
	for _, path := range a.magpieRouteFiles {
		if magpieConfig(path) {
			return true
		}
	}
	if id, _, _ := strings.Cut(a.ID, "@wsl:"); id == "claude" && a.Path != "" {
		return magpieConfig(filepath.Join(filepath.Dir(a.Path), "settings.local.json"))
	}
	return false
}

func (a *Agent) checkMagpieOwnership() error {
	if a.ManagedByMagpie() {
		return &MagpieOwnershipError{Agent: a.Name, Handoff: a.MagpieHandoff()}
	}
	return nil
}

// MagpieOwnershipError means the agent's shared configuration is already
// used by Magpie and ordinary Pigeon connections leave it alone.
type MagpieOwnershipError struct {
	Agent   string
	Handoff bool
}

const MagpieOwnershipSaid = "{agent} is configured for Magpie. Disconnect it in Magpie before connecting it to Pigeon."

func (e *MagpieOwnershipError) Error() string {
	return strings.ReplaceAll(MagpieOwnershipSaid, "{agent}", e.Agent)
}
