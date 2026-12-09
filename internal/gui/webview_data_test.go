//go:build !nogui

package gui

import (
	"path/filepath"
	"runtime"
	"testing"
)

func TestWindowsOptionsWebViewData(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	want := ""
	if runtime.GOOS == "windows" {
		want = filepath.Join(home, ".pigeon", "webview2")
	}
	o := windowsOptions()
	if o.WebviewUserDataPath != want || !o.DisableQuitOnLastWindowClosed {
		t.Fatalf("WebView2 directory = %q, want %q; quit-on-close disabled = %t", o.WebviewUserDataPath, want, o.DisableQuitOnLastWindowClosed)
	}
}
