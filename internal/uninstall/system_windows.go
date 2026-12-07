package uninstall

import (
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/registry"

	"github.com/yetone/magpie/internal/product"
)

const schemeKey = `Software\Classes\` + product.Scheme

// unregisterScheme takes out the pigeon:// handler registered for exe,
// or one pointing to an exe that is gone.
func unregisterScheme(exe string) error {
	return removeSchemeKey(schemeKey, exe)
}

func removeSchemeKey(key, exe string) error {
	k, err := registry.OpenKey(registry.CURRENT_USER, key+`\shell\open\command`, registry.QUERY_VALUE)
	if err != nil {
		return nil
	}
	v, _, _ := k.GetStringValue("")
	k.Close()
	if run, _, ok := strings.Cut(strings.TrimPrefix(v, `"`), `"`); ok && !strings.EqualFold(filepath.Clean(run), filepath.Clean(exe)) {
		if _, err := os.Stat(run); err == nil {
			return nil // another magpie's
		}
	}
	for _, sub := range []string{`\shell\open\command`, `\shell\open`, `\shell`, `\DefaultIcon`, ``} {
		if err := registry.DeleteKey(registry.CURRENT_USER, key+sub); err != nil && err != registry.ErrNotExist {
			return err
		}
	}
	return nil
}

// Folders already includes the Pigeon profile from appdir.WebView.
func webData() []string { return nil }
