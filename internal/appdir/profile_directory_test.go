package appdir

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestPrepareProfileKeepsExistingInstalledPath(t *testing.T) {
	home := t.TempDir()
	t.Setenv(homeVar(), home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_CACHE_HOME", "")
	previous := legacyConfig
	t.Cleanup(func() { legacyConfig = previous })
	old := filepath.Join(home, ".config", "pigeon")
	remote := t.TempDir()
	touch(t, filepath.Join(remote, "settings.json"))
	if err := os.MkdirAll(filepath.Dir(old), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := dirLink(remote, old); err != nil {
		t.Fatal(err)
	}
	if err := PrepareProfile(false); err != nil {
		t.Fatal(err)
	}
	if got := Config(); got != old || readThrough(t, filepath.Join(got, "settings.json")) != "x" {
		t.Fatalf("installed profile = %q, want %q with its existing settings", got, old)
	}
	if got := Cache(); got != filepath.Join(home, ".cache", "pigeon") {
		t.Fatalf("legacy cache = %q", got)
	}
	if err := os.RemoveAll(remote); err != nil {
		t.Fatal(err)
	}
	if err := PrepareProfile(false); err != nil {
		t.Fatal(err)
	}
	var unavailable *UnreachableError
	if err := Unreachable(); !errors.As(err, &unavailable) || unavailable.Link != old {
		t.Fatalf("disconnected installed profile = %v, want an unavailable link at %q", err, old)
	}
	explicit := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", explicit)
	if got := Config(); got != filepath.Join(explicit, "pigeon") {
		t.Fatalf("explicit profile = %q", got)
	}
}

func TestImportPortableProfileKeepsOriginalAndExistingSharedData(t *testing.T) {
	from := filepath.Join(t.TempDir(), "pigeon-data")
	to := profileDir(t.TempDir())
	for _, name := range []string{"settings.json", "providers.json", filepath.Join("usage", "day.json")} {
		touch(t, filepath.Join(from, name))
	}
	if err := importPortableProfile(from, to); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{from, to} {
		if got := readThrough(t, filepath.Join(dir, "usage", "day.json")); got != "x" {
			t.Fatalf("usage in %s = %q", dir, got)
		}
	}
	settings := filepath.Join(to, "settings.json")
	if err := os.WriteFile(settings, []byte("updated"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := importPortableProfile(from, to); err != nil {
		t.Fatal(err)
	}
	if got := readThrough(t, settings); got != "updated" {
		t.Fatalf("second launch replaced the shared settings with %q", got)
	}
}

func TestBuildsShareDefaultProfileDirectory(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_CACHE_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")

	previous := portableBuild
	t.Cleanup(func() { portableBuild = previous })
	for _, tc := range []struct{ name, flag string }{
		{"installed", "0"},
		{"portable build", "1"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			portableBuild = tc.flag
			want := filepath.Join(home, ".pigeon")
			if got := Config(); got != want {
				t.Errorf("config = %q, want %q", got, want)
			}
			if got, want := Cache(), filepath.Join(want, "cache"); got != want {
				t.Errorf("cache = %q, want %q", got, want)
			}
			if got, want := Logs(), filepath.Join(want, "logs"); got != want {
				t.Errorf("logs = %q, want %q", got, want)
			}
		})
	}
}

func TestMoveDefaultProfileWithNestedCacheAndLogs(t *testing.T) {
	home := t.TempDir()
	t.Setenv(homeVar(), home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_CACHE_HOME", "")
	t.Setenv("XDG_STATE_HOME", "")
	touch(t, filepath.Join(Config(), "settings.json"))
	touch(t, filepath.Join(Cache(), "catalog.json"))
	touch(t, filepath.Join(Logs(), "app.log"))

	root, err := Target(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := Move(root); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(root, "config")
	cache := filepath.Join(cfg, "cache")
	if got := Where(); got.ConfigAt != cfg || got.CacheAt != cache {
		t.Fatalf("moved profile = %+v, want config %q and cache %q", got, cfg, cache)
	}
	if got := readThrough(t, filepath.Join(cfg, "logs", "app.log")); got != "x" {
		t.Fatalf("moved log = %q", got)
	}
	if err := Move(""); err != nil {
		t.Fatal(err)
	}
	if got := Where(); got.ConfigAt != "" || got.CacheAt != "" {
		t.Fatalf("restored profile = %+v", got)
	}
	if got := readThrough(t, filepath.Join(Cache(), "catalog.json")); got != "x" {
		t.Fatalf("restored cache = %q", got)
	}
}
