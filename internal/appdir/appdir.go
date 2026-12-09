// Package appdir resolves Pigeon's per-user storage for every distribution.
package appdir

import (
	"path/filepath"
	"runtime"
	"strings"

	"github.com/yetone/magpie/internal/product"
)

// portableBuild is set by the single-file Windows release target.
var portableBuild = "0"

// PortableBuild reports whether Windows should run this EXE in place.
func PortableBuild() bool { return portableBuild == "1" }

func profileDir(home string) string { return Join(home, "."+product.ID) }

// Config holds settings, accounts, plugins, usage and the rest of Pigeon's state.
func Config() string {
	if x := Getenv("XDG_CONFIG_HOME"); x != "" {
		return Join(x, product.ID)
	}
	if legacyConfig != "" {
		return legacyConfig
	}
	return profileDir(mustHome())
}

// Redirected reports the default profile when XDG_CONFIG_HOME selects another.
func Redirected() string {
	if Getenv("XDG_CONFIG_HOME") == "" {
		return ""
	}
	h, err := Home()
	if err != nil {
		return ""
	}
	def, err := existingProfile(h)
	if err == nil && !same(def, Config()) {
		return def
	}
	return ""
}

// Cache holds rebuildable data such as model catalogs and session indexes.
func Cache() string {
	if x := Getenv("XDG_CACHE_HOME"); x != "" {
		return Join(x, product.ID)
	}
	if legacyConfig != "" && Getenv("XDG_CONFIG_HOME") == "" {
		return Join(Join(mustHome(), ".cache"), product.ID)
	}
	return Join(Config(), "cache")
}

// Logs holds Pigeon's desktop logs and its macOS service log.
func Logs() string {
	if x := Getenv("XDG_STATE_HOME"); x != "" {
		return Join(x, product.ID)
	}
	return Join(Config(), "logs")
}

// WebView holds the Windows WebView2 profile shared by all Pigeon EXEs.
func WebView() string {
	if runtime.GOOS != "windows" {
		return ""
	}
	return Join(Config(), "webview2")
}

// within reports whether path is in the rooted directory dir.
func within(path, dir string) bool {
	if !rooted(dir) {
		return false
	}
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
