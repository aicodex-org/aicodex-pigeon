package update

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestSharedCacheStagesReadOnlyExecutablesSeparately(t *testing.T) {
	root := t.TempDir()
	cache := filepath.Join(root, "cache")
	oldCache := stageCache
	stageCache = func() string { return cache }
	t.Cleanup(func() { stageCache = oldCache })

	var executables, staged []string
	for _, name := range []string{"installed", "portable"} {
		// A file in place of the parent makes it unwritable without relying on
		// permissions, which differ on Windows and under administrator accounts.
		parent := filepath.Join(root, name)
		if err := os.WriteFile(parent, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		exe := filepath.Join(parent, "pigeon.exe")
		stage, err := binaryStage(exe)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(stage, []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		executables = append(executables, exe)
		staged = append(staged, stage)
	}
	if staged[0] == staged[1] {
		t.Fatalf("both executables staged at %q", staged[0])
	}
	for i, exe := range executables {
		if !inFolder(staged[i], cache) || !slices.Contains(stagedFiles(exe), staged[i]) {
			t.Fatalf("staged update for %s outside discovery: %s", exe, staged[i])
		}
	}
	removeStaged(executables[0])
	if data, err := os.ReadFile(staged[1]); err != nil || string(data) != "portable" {
		t.Fatalf("portable payload after clearing installed payload = %q, %v", data, err)
	}
}
