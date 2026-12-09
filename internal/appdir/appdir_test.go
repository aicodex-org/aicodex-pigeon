package appdir

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

// root is a temp folder with its links followed (/private/var on macOS).
func root(t *testing.T) string {
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func touch(t *testing.T, p string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestWebView(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv(homeVar(), t.TempDir())
	want := ""
	if runtime.GOOS == "windows" {
		want = filepath.Join(Config(), "webview2")
	}
	if got := WebView(); got != want {
		t.Fatalf("WebView() = %q, want %q", got, want)
	}
}
