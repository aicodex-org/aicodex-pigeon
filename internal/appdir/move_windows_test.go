package appdir

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

// Without Developer Mode a user may not make symlinks (#973): magpie's
// folders are linked by a junction, which moves and comes back the same.
func TestMoveByJunction(t *testing.T) {
	old := symlink
	symlink = func(string, string) error {
		return &os.LinkError{Op: "symlink", Err: windows.ERROR_PRIVILEGE_NOT_HELD}
	}
	t.Cleanup(func() { symlink = old })
	moveAndBack(t)
}

func TestMoveTargetRefusesJunctionIntoProfile(t *testing.T) {
	cfg, cache, disk := moveHome(t)
	inside := filepath.Join(cfg, "empty")
	if err := os.Mkdir(inside, 0o700); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(disk, MoveName)
	if err := Junction(inside, root); err != nil {
		t.Fatal(err)
	}
	if _, err := Target(disk); err == nil {
		t.Error("Target accepted a junction into the profile")
	}
	if err := Move(root); err == nil {
		t.Fatal("Move accepted a junction into the profile")
	}
	checkFiles(t, cfg, cache)
}

func TestCrossVolumeMoveKeepsNestedJunctions(t *testing.T) {
	t.Setenv("USERPROFILE", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_CACHE_HOME", "")
	old := rename
	rename = func(string, string) error { return errors.New("cross-device link") }
	t.Cleanup(func() { rename = old })

	externalSkill := t.TempDir()
	touch(t, filepath.Join(externalSkill, "SKILL.md"))
	skill := filepath.Join(Config(), "library", "skill")
	if err := os.MkdirAll(filepath.Dir(skill), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := Junction(externalSkill, skill); err != nil {
		t.Fatal(err)
	}
	touch(t, filepath.Join(Cache(), "catalog.json"))

	root, err := Target(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := Move(root); err != nil {
		t.Fatal(err)
	}
	for _, goHome := range []bool{false, true} {
		if goHome {
			if err := Move(""); err != nil {
				t.Fatal(err)
			}
		}
		if dest, ok := linkOf(skill); !ok || !same(dest, externalSkill) {
			t.Fatalf("skill points to %q (linked %t), want %q", dest, ok, externalSkill)
		}
		if got := readThrough(t, filepath.Join(skill, "SKILL.md")); got != "x" {
			t.Fatalf("skill content = %q", got)
		}
	}
}

func TestCopyTreeKeepsRelativeDirectorySymlink(t *testing.T) {
	from, to := t.TempDir(), t.TempDir()
	target := "z-target"
	touch(t, filepath.Join(from, target, "settings.json"))
	if err := os.Symlink(target, filepath.Join(from, "a-link")); err != nil {
		if errors.Is(err, windows.ERROR_PRIVILEGE_NOT_HELD) {
			t.Skip("creating a symbolic link requires Windows Developer Mode or administrator privileges")
		}
		t.Fatal(err)
	}
	if err := copyTree(from, to); err != nil {
		t.Fatal(err)
	}
	if got := readThrough(t, filepath.Join(to, "a-link", "settings.json")); got != "x" {
		t.Fatalf("relative link content = %q", got)
	}
}
