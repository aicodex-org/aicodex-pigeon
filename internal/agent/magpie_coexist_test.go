package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/magpie/internal/gateway"
)

func TestMagpieWiringProtectsExistingAgent(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "settings.json")
	routes := filepath.Join(dir, "models.json")
	config := `{"defaultProvider":"magpie","defaultModel":"relay/model"}`
	modelConfig := `{"providers":{"magpie":{"baseUrl":"http://127.0.0.1:3425/v1"}}}`
	for p, data := range map[string]string{path: config, routes: modelConfig} {
		if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writes := 0
	write := func() error { writes++; return nil }
	a := &Agent{
		ID: "coexist-test", Name: "Test Agent", Path: path, magpieRouteFiles: []string{routes},
		Sync: write, Join: func() (bool, error) { return true, write() }, Unwire: write,
		Fields: []Field{{Key: "model", Get: func() string { return "magpie" }, Set: func(string) error { return write() }}},
	}
	if a.Wired() {
		t.Fatal("Pigeon claims an agent connected to Magpie")
	}
	for name, action := range map[string]func() error{
		"connect": a.Connect, "reapply": a.Reapply,
		"apply": func() error { return a.Apply("model", "relay/new") },
		"pick":  func() error { return a.Pick("model", "relay/new") },
	} {
		if err := action(); err == nil || !strings.Contains(err.Error(), "Disconnect it in Magpie") {
			t.Errorf("%s = %v, want Magpie ownership error", name, err)
		}
	}
	if err := a.Disconnect(); err != nil {
		t.Fatal(err)
	}
	saved := syncAgents
	t.Cleanup(func() { syncAgents = saved })
	syncAgents = func() []*Agent { return []*Agent{a} }
	SyncCatalog()
	if writes != 0 || stashShared()[a.ID+".connect.was"] != "" {
		t.Fatal("Pigeon wrote config or recorded ownership of Magpie's agent")
	}
	if err := os.WriteFile(routes, []byte(strings.ReplaceAll(modelConfig, "http://127.0.0.1:3425", gateway.URL())), 0o600); err != nil {
		t.Fatal(err)
	}
	if a.ManagedByMagpie() || !a.Wired() {
		t.Fatal("Pigeon route was not recognized after replacement")
	}
}

func TestMagpieCodexCatalogSurvivesPigeonSync(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, ".codex")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	const magpieCatalog = `{"models":[{"slug":"old/model"}]}`
	path := filepath.Join(dir, "magpie-desktop-models.json")
	if err := os.WriteFile(path, []byte(magpieCatalog), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := codex(home).Sync(); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != magpieCatalog {
		t.Fatalf("Magpie's catalog after Pigeon sync = %q, %v", got, err)
	}
}

func TestMagpieWiringRecognizesSharedRoutes(t *testing.T) {
	for _, tt := range []struct {
		name, config string
		want         bool
	}{
		{"IPv6 loopback", `base_url = "http://[::1]:3425/v1"`, true},
		{"loopback relay", `base_url = "http://127.0.0.1:18088/relay/http://127.0.0.1:3425/v1"`, true},
		{"Magpie provider in WSL", "[model_providers.magpie]\nbase_url = 'http://172.20.0.1:3425/v1'", true},
		{"Magpie generated comment", "openai_base_url = 'http://127.0.0.1:4400/backend-api/codex' # Disconnect in magpie or `magpie uninstall` undoes it", true},
		{"unrelated remote server", `base_url = "https://models.example.com:3425/v1"`, false},
		{"Pigeon provider at Pigeon gateway", `base_url = "` + gateway.URL() + `/v1"`, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.toml")
			if err := os.WriteFile(path, []byte(tt.config), 0o600); err != nil {
				t.Fatal(err)
			}
			if got := magpieConfig(path); got != tt.want {
				t.Fatalf("magpieConfig = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestMagpieStatusLineSurvivesPigeonTurningOff(t *testing.T) {
	config := "[features]\ntui_extensions_statusline = true\n" +
		"[mcp_servers.quota_line]\ncommand = 'magpie'\nargs = ['statusline', '--codex']\n" +
		"[tui]\nstatus_line_provider = { server = 'quota_line', tool = 'statusline' }\n"
	home, read := codexHome(t, "", config)
	f := codex(home).Field("statusline")
	if f.Get() != "" {
		t.Fatal("Pigeon claims Magpie's status line")
	}
	if err := f.Set(""); err != nil {
		t.Fatal(err)
	}
	if got := read(); got != config {
		t.Fatalf("Magpie's status line after turning Pigeon's off:\n%s", got)
	}
}
