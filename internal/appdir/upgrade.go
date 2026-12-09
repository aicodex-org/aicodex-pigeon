package appdir

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/yetone/magpie/internal/product"
)

// The old installed path still identifies credentials in the system vault
// and can be referenced by agent configs. Keep using it for existing installs.
var legacyConfig string

// PrepareProfile selects the profile before startup reads it. A server or
// desktop launch can also initialize a shared profile from a portable EXE.
func PrepareProfile(importPortable bool) error {
	if Getenv("XDG_CONFIG_HOME") != "" {
		return nil
	}
	home, err := Home()
	if err != nil {
		return err
	}
	dir, err := existingProfile(home)
	if err != nil {
		return err
	}
	if !same(dir, profileDir(home)) {
		legacyConfig = dir
		return nil
	}
	if !importPortable || !PortableBuild() {
		return nil
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if real, err := filepath.EvalSymlinks(exe); err == nil {
		exe = real
	}
	return importPortableProfile(filepath.Join(filepath.Dir(exe), product.ID+"-data"), dir)
}

// existingProfile treats a disconnected profile link as present. Startup
// will report the unavailable disk instead of choosing a different profile.
func existingProfile(home string) (string, error) {
	current := profileDir(home)
	legacy := filepath.Join(home, ".config", product.ID)
	for _, dir := range []string{current, legacy} {
		for _, path := range []string{dir, dir + checkSuffix} {
			if _, err := os.Lstat(path); err == nil {
				return dir, nil
			} else if !errors.Is(err, fs.ErrNotExist) {
				return "", err
			}
		}
	}
	return current, nil
}

// importPortableProfile copies an existing single-file EXE's profile into
// the shared location on first use. The original stays available to the old
// EXE and to any agent whose config refers to files in that directory.
func importPortableProfile(from, to string) error {
	for _, path := range []string{to, to + checkSuffix} {
		if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	// A folder alongside the EXE may have been created by another tool.
	// Use the same markers by which earlier Pigeon releases identified data.
	hasProfile := false
	for _, name := range []string{"settings.json", "providers.json", "logins.json"} {
		info, err := os.Stat(filepath.Join(from, name))
		if err == nil && info.Mode().IsRegular() {
			hasProfile = true
			break
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if !hasProfile {
		return nil
	}
	if HeldBy != nil {
		ps, err := HeldBy()
		if err != nil {
			return fmt.Errorf("couldn't check whether the old portable Pigeon is still running: %w", err)
		}
		if len(Holding(ps, []string{from}, os.Getpid())) != 0 {
			return fmt.Errorf("close the old portable Pigeon before copying its profile from %s", from)
		}
	}
	if err := copyPortableProfile(from, to); err != nil {
		return fmt.Errorf("couldn't copy the existing Pigeon profile from %s to %s: %w", from, to, err)
	}
	return nil
}

func copyPortableProfile(from, to string) error {
	src, err := resolveMovePath(from)
	if err != nil {
		return err
	}
	dest, err := movePath(to)
	if err != nil {
		return err
	}
	if same(dest, src) || within(dest, src) || within(src, dest) {
		return errors.New("the profile directories overlap")
	}
	stage, err := os.MkdirTemp(filepath.Dir(dest), ".pigeon-profile-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err := copyTree(src, stage); err != nil {
		return err
	}
	if _, err := os.Lstat(dest); !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Rename(stage, dest); err != nil {
		if _, statErr := os.Lstat(dest); statErr == nil {
			return nil // a concurrent launch created the shared profile
		}
		return err
	}
	return nil
}
