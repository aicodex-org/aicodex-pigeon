//go:build windows && !nogui

package gui

import (
	"testing"

	"github.com/yetone/magpie/internal/update"
	"golang.org/x/sys/windows"
)

func TestDownloadedAppLeavesHandoffToTheRunningProfile(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("CI", "true")
	t.Setenv(update.NoInstallEnv, "1")
	h, err := windows.CreateMutex(nil, false, windows.StringToUTF16Ptr(instanceMutex(instanceID())))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { windows.CloseHandle(h) })
	previous := update.AskFolder
	t.Cleanup(func() { update.AskFolder = previous })
	update.AskFolder = func(string, func(string) error) string { return "sentinel" }

	if from, to := settleDownloadedApp(); from != "" || to != "" {
		t.Fatalf("installation handoff from %q to %q while the profile is open", from, to)
	}
	if update.AskFolder == nil || update.AskFolder("", nil) != "sentinel" {
		t.Fatal("automatic installation was prepared for a second launch")
	}
}

// TestNoInstallQuestionOnCI: started with CI set, as the release
// workflow's windows-check starts dist\magpie-windows-amd64.exe, the app
// has no dialog to ask in, so update.Settle runs the copy where it is
// and the gateway comes up (v0.1.4160 to v0.1.4166 never did).
func TestNoInstallQuestionOnCI(t *testing.T) {
	was := update.AskFolder
	t.Cleanup(func() { update.AskFolder = was })
	update.AskFolder = func(string, func(string) error) string { return "" }
	t.Setenv("CI", "true")
	askInstallFolder()
	if update.AskFolder != nil {
		t.Fatal("asks where to install with CI=true")
	}
}
