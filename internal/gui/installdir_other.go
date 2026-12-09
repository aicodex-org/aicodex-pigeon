//go:build !windows && !nogui

package gui

// Only Windows installs a download on first launch.
func settleDownloadedApp() (from, to string) { return "", "" }
