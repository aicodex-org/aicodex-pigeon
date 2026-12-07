package omarchy

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWidgetFiles(t *testing.T) {
	exe := `/opt/my "apps"/pigeon`
	files, err := widget(exe)
	if err != nil {
		t.Fatal(err)
	}
	var m struct {
		ID          string
		Kinds       []string
		EntryPoints struct{ BarWidget string }
	}
	if err := json.Unmarshal(files["manifest.json"], &m); err != nil {
		t.Fatal(err)
	}
	if m.ID != WidgetID || len(m.Kinds) != 1 || m.Kinds[0] != "bar-widget" || m.EntryPoints.BarWidget != "Widget.qml" {
		t.Errorf("manifest: %+v", m)
	}
	qml := string(files["Widget.qml"])
	if strings.Contains(qml, "__PIGEON__") || !strings.Contains(qml, `pigeon: "/opt/my \"apps\"/pigeon"`) {
		t.Errorf("the executable isn't written in, quoted:\n%s", qml)
	}
	for _, s := range []string{`[root.pigeon, "panel"]`, `[root.pigeon, "app"]`, `moduleName: "` + WidgetID + `"`, "Qt.RightButton"} {
		if !strings.Contains(qml, s) {
			t.Errorf("Widget.qml lacks %s", s)
		}
	}
}

// KeepWidget does nothing when the widget isn't in, and nothing (running no
// omarchy command, which isn't here) when it is and is up to date.
func TestKeepWidget(t *testing.T) {
	cfg := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", cfg)
	t.Setenv("PATH", t.TempDir())
	magpie := filepath.Join(cfg, "omarchy", "plugins", "usemagpie.magpie")
	if err := os.MkdirAll(magpie, 0o755); err != nil {
		t.Fatal(err)
	}
	oldManifest := filepath.Join(magpie, "manifest.json")
	const upstream = `{"id":"usemagpie.magpie"}`
	if err := os.WriteFile(oldManifest, []byte(upstream), 0o644); err != nil {
		t.Fatal(err)
	}
	if WidgetOn() {
		t.Fatal("Magpie's widget was detected as Pigeon's")
	}
	if err := KeepWidget("/usr/bin/pigeon"); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(oldManifest); err != nil || string(b) != upstream {
		t.Fatalf("Magpie widget changed: %s, %v", b, err)
	}
	if WidgetOn() {
		t.Fatal("KeepWidget put it in")
	}
	files, _ := widget("/usr/bin/pigeon")
	os.MkdirAll(widgetDir(), 0o755)
	for name, b := range files {
		os.WriteFile(filepath.Join(widgetDir(), name), b, 0o644)
	}
	if err := KeepWidget("/usr/bin/pigeon"); err != nil {
		t.Fatalf("up to date: %v", err)
	}
	// moved: it is written again, then the shell is asked to load it
	if err := KeepWidget("/opt/pigeon"); err == nil || !strings.Contains(err.Error(), "omarchy") {
		t.Fatalf("moved: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(widgetDir(), "Widget.qml")); !strings.Contains(string(b), `"/opt/pigeon"`) {
		t.Error("not rewritten")
	}
}
