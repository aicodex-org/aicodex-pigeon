package main

import (
	"os"
	"path/filepath"
	"testing"
)

// #3737: pigeon.com hands the app what was typed after `pigeon` as it
// was typed, runs the program its trailer names, and leaves a command that
// opens the window to run on its own.
func TestArgsOf(t *testing.T) {
	for line, want := range map[string]string{
		`pigeon`:              ``,
		`pigeon plugin login`: `plugin login`,
		`pigeon   version`:    `version`,
		`"C:\Program Files\m\pigeon.com" "a b" c`: `"a b" c`,
		`"C:\m\pigeon" x`:                         `x`,
		`C:\m\pigeon.com	-v`:                      `-v`,
		`"unclosed`:                               ``,
	} {
		if got := argsOf(line); got != want {
			t.Errorf("argsOf(%q) = %q, want %q", line, got, want)
		}
	}
}

func TestOpensWindow(t *testing.T) {
	for _, a := range [][]string{nil, {"app"}, {"gui"}, {"tray"}, {"panel"}, {"-Embedding"}, {"PIGEON://open"}} {
		if !opensWindow(a) {
			t.Errorf("%q waited for as a terminal command", a)
		}
	}
	for _, a := range [][]string{{"version"}, {"plugin", "login"}, {"serve"}, {"backup", "app"}, {"magpie://open"}} {
		if opensWindow(a) {
			t.Errorf("%q not waited for", a)
		}
	}
}

func TestTargetName(t *testing.T) {
	dir := t.TempDir()
	com := filepath.Join(dir, "pigeon.com")
	body := make([]byte, 4096)
	write := func(b []byte) {
		t.Helper()
		if err := os.WriteFile(com, b, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	write(append(append(append(body, 0), "pigeon-windows-amd64 (1).exe"...), magic...))
	if got := targetName(com); got != "pigeon-windows-amd64 (1).exe" {
		t.Fatalf("trailer's name: %q", got)
	}
	// no trailer, or one naming a path: its own name with .exe
	write(body)
	if got := targetName(com); got != "pigeon.exe" {
		t.Fatalf("no trailer: %q", got)
	}
	write(append(append(append(body, 0), "../evil.exe"...), magic...))
	if got := targetName(com); got != "pigeon.exe" {
		t.Fatalf("a path in the trailer: %q", got)
	}
}
