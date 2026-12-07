package darwin

import (
	"encoding/xml"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
)

// plistDict reads a plist file's top-level dict: each key and its value,
// a bool as "true"/"false" and anything else as its text.
func plistDict(t *testing.T, name string) map[string]string {
	t.Helper()
	f, err := os.Open(name)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	d := xml.NewDecoder(f)
	d.Strict = false
	out := map[string]string{}
	depth, key := 0, ""
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			return out
		}
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		switch e := tok.(type) {
		case xml.StartElement:
			depth++
			// plist > dict > key or value
			if depth != 3 {
				continue
			}
			switch e.Name.Local {
			case "true", "false":
				out[key] = e.Name.Local
				continue
			}
			var s string
			if err := d.DecodeElement(&s, &e); err != nil && e.Name.Local == "key" {
				t.Fatalf("%s: %v", name, err)
			}
			depth--
			if e.Name.Local == "key" {
				key = s
			} else {
				out[key] = s
			}
		case xml.EndElement:
			depth--
		}
	}
}

// An MCP server, agent or tool Pigeon starts is its child, so macOS
// asks about its Apple Events on Pigeon's behalf. Under the hardened
// runtime a signed app sends them only with the apple-events entitlement
// and an NSAppleEventsUsageDescription; without either, every event fails
// with -1743 (errAEEventNotPermitted) and no prompt is shown.
func TestAppSendsAppleEvents(t *testing.T) {
	ent := plistDict(t, "pigeon.entitlements")
	if ent["com.apple.security.automation.apple-events"] != "true" {
		t.Errorf("pigeon.entitlements: com.apple.security.automation.apple-events = %q, want true (%v)", ent["com.apple.security.automation.apple-events"], ent)
	}
	info := plistDict(t, "Info.plist")
	if strings.TrimSpace(info["NSAppleEventsUsageDescription"]) == "" {
		t.Errorf("Info.plist has no NSAppleEventsUsageDescription (%v)", info)
	}
}

// macOS needs NSLocalNetworkUsageDescription to explain why the app
// requests access to network devices (Apple's TN3179).
func TestAppSaysWhyItUsesTheLocalNetwork(t *testing.T) {
	info := plistDict(t, "Info.plist")
	if strings.TrimSpace(info["NSLocalNetworkUsageDescription"]) == "" {
		t.Errorf("Info.plist has no NSLocalNetworkUsageDescription (%v)", info)
	}
}

func TestBundleHasPigeonIdentity(t *testing.T) {
	want := map[string]string{
		"CFBundleIdentifier":  "com.leagsoft.pigeon",
		"CFBundleName":        "aicodex-pigeon",
		"CFBundleDisplayName": "联软信鸽",
		"CFBundleExecutable":  "pigeon",
		"CFBundleIconFile":    "pigeon.icns",
	}
	info := plistDict(t, "Info.plist")
	for key, value := range want {
		if got := info[key]; got != value {
			t.Errorf("%s = %q, want %q", key, got, value)
		}
	}
}

// Each entitlement was added on purpose: a new key changes what macOS
// lets Pigeon, and everything it starts, do.
func TestEntitlementsKnown(t *testing.T) {
	known := map[string]bool{
		"com.apple.security.automation.apple-events": true,
	}
	for k := range plistDict(t, "pigeon.entitlements") {
		if !known[k] {
			t.Errorf("pigeon.entitlements has %s: add it to known here, with why", k)
		}
	}
}
