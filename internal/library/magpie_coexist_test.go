package library

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMagpieLibraryCopySurvivesPigeonSync(t *testing.T) {
	sandbox(t)
	dir := filepath.Join(sharedSkillsDir(), "magpie-skill")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"SKILL.md": "Magpie's skill\n", ".magpie-library": "from Magpie\n"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Sync(); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(dir, "SKILL.md")); err != nil || string(got) != "Magpie's skill\n" {
		t.Fatalf("Magpie's copy after Pigeon sync = %q, %v", got, err)
	}
}
