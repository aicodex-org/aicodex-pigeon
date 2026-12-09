package appdir

import (
	"path/filepath"
	"testing"
)

func TestLogsRespectExplicitStateDirectory(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_STATE_HOME", dir)
	if got, want := Logs(), filepath.Join(dir, "pigeon"); got != want {
		t.Fatalf("Logs() = %q, want %q", got, want)
	}
}
