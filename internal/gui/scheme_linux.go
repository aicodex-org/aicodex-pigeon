package gui

import (
	"bytes"
	_ "embed"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/yetone/magpie/internal/appdir"
	"github.com/yetone/magpie/internal/proc"
	"github.com/yetone/magpie/internal/product"
)

// desktopIcon is the entry's Icon=magpie, put in the user's icon theme: the
// release binary run as downloaded has no package or install.sh to put it
// there, and the app grid drew a gear without it (#2626). It is the same
// picture install.sh downloads (go run build/icon/gen.go app 256).
//
//go:embed icon-256.png
var desktopIcon []byte

// dataHome is $XDG_DATA_HOME, or ~/.local/share without it.
func dataHome() string {
	if data := appdir.Getenv("XDG_DATA_HOME"); data != "" {
		return data
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".local", "share")
}

// registerScheme makes magpie:// links open this executable: a desktop
// entry that claims the scheme, then the desktop's default for it. The
// entry also binds magpie's windows to it (StartupWMClass) and has its icon
// installed beside it. An entry that already runs this executable, claims
// it and names the window class is left alone.
func registerScheme() error {
	// The package supplies the host entry; this executable is inside the sandbox.
	if os.Getenv("FLATPAK_ID") != "" {
		return nil
	}
	// a Nix or Guix package's wrapper, by the profile's link: the store
	// path changes with each upgrade, and the binary it wraps can't start
	// the GUI by itself
	exe := appdir.Launcher()
	if exe == "" {
		var err error
		if exe, err = os.Executable(); err != nil {
			return err
		}
	}
	return registerDesktop(exe, dataHome())
}

const desktopEntryName = product.ID + ".desktop"
const desktopMIME = "x-scheme-handler/" + product.Scheme

func registerDesktop(exe, data string) error {
	dir := filepath.Join(data, "applications")
	path := filepath.Join(dir, desktopEntryName)
	old, err := os.ReadFile(path)
	if packagedDesktop(exe) {
		// The DEB supplies this entry and its icon. Undo only an exact,
		// generated preview entry that would shadow the package's file.
		if err == nil {
			if !generatedDesktop(string(old)) {
				return nil
			}
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				return err
			}
			_ = proc.Command("update-desktop-database", dir).Run()
		} else if !os.IsNotExist(err) {
			return err
		}
		current, err := proc.Command("xdg-mime", "query", "default", desktopMIME).Output()
		if err != nil || len(bytes.TrimSpace(current)) != 0 {
			return err
		}
		return proc.Command("xdg-mime", "default", desktopEntryName, desktopMIME).Run()
	}
	iconErr := installIcon(data)
	if err == nil && strings.Contains(string(old), "Exec="+exe+" %u") && strings.Contains(string(old), desktopMIME) &&
		strings.Contains(string(old), "\nStartupWMClass="+programName+"\n") {
		return iconErr
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(desktopEntry(exe)), 0o644); err != nil {
		return err
	}
	_ = proc.Command("update-desktop-database", dir).Run()
	return errors.Join(iconErr, proc.Command("xdg-mime", "default", desktopEntryName, desktopMIME).Run())
}

func desktopEntry(exe string) string {
	return `[Desktop Entry]
Type=Application
Name=` + product.DisplayName + `
Comment=Every agent's model. One place.
Exec=` + exe + ` %u
Icon=` + product.ID + `
StartupWMClass=` + programName + `
Categories=Development;Utility;
MimeType=` + desktopMIME + `;
Terminal=false
`
}

func generatedDesktop(entry string) bool {
	_, rest, _ := strings.Cut(entry, "\nExec=")
	path, _, _ := strings.Cut(rest, "\n")
	return path != "" && entry == desktopEntry(strings.TrimSuffix(path, " %u"))
}

func packagedDesktop(exe string) bool {
	if exe != "/usr/bin/"+product.ID {
		return false
	}
	dirs := os.Getenv("XDG_DATA_DIRS")
	if dirs == "" {
		dirs = "/usr/local/share:/usr/share"
	}
	for _, dir := range filepath.SplitList(dirs) {
		if !filepath.IsAbs(dir) {
			continue
		}
		body, err := os.ReadFile(filepath.Join(dir, "applications", desktopEntryName))
		if os.IsNotExist(err) {
			continue
		}
		// The first actual desktop file wins, including an override.
		entry := "\n" + string(body) + "\n"
		return err == nil && strings.Contains(entry, "\nExec="+exe+" %u\n") &&
			strings.Contains(entry, "\nStartupWMClass="+programName+"\n") &&
			strings.Contains(entry, "\nMimeType="+desktopMIME+";\n")
	}
	return false
}

// installIcon puts magpie's icon where the entry's Icon=magpie is looked
// up, the user's hicolor theme, unless the same picture is there already.
func installIcon(data string) error {
	dir := filepath.Join(data, "icons", "hicolor", "256x256", "apps")
	path := filepath.Join(dir, product.ID+".png")
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, desktopIcon) {
		return nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp := path + ".new"
	if err := os.WriteFile(tmp, desktopIcon, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// keepWebData brings a Pigeon profile created with the downloaded
// executable's name into the profile GTK now uses for Pigeon.
func keepWebData() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	moveWebData(filepath.Base(exe))
}

func moveWebData(old string) {
	if !strings.HasPrefix(old, product.ID+"-") {
		return
	}
	data := dataHome()
	from, to := filepath.Join(data, old), filepath.Join(data, programName)
	if fi, err := os.Stat(filepath.Join(from, "localstorage")); err != nil || !fi.IsDir() {
		return
	}
	// An existing profile, even an empty one, owns this destination.
	if err := unix.Renameat2(unix.AT_FDCWD, from, unix.AT_FDCWD, to, unix.RENAME_NOREPLACE); err != nil && !errors.Is(err, os.ErrExist) {
		log.Println("webview data:", err)
	}
}
