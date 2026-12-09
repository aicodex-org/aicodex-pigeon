//go:build !windows

package appdir

import (
	"io/fs"
	"os"
	"path/filepath"
)

func resolveMovePath(path string) (string, error) { return filepath.EvalSymlinks(path) }

// dirLink makes link a link to the folder target.
func dirLink(target, link string) error { return os.Symlink(target, link) }

func copyLink(src, dst string, _ fs.FileInfo) error {
	target, err := os.Readlink(src)
	if err != nil {
		return err
	}
	return os.Symlink(target, dst)
}
