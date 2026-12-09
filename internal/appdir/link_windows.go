//go:build windows

package appdir

import (
	"encoding/binary"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf16"

	"golang.org/x/sys/windows"
)

// filepath.EvalSymlinks follows symbolic links but skips Windows junctions.
// A directory handle resolves both, including junctions in ancestor paths.
func resolveMovePath(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	buf := make([]uint16, 256)
	for {
		n, err := windows.GetFinalPathNameByHandle(windows.Handle(f.Fd()), &buf[0], uint32(len(buf)), 0)
		if err != nil {
			return "", &os.PathError{Op: "resolve", Path: path, Err: err}
		}
		if n < uint32(len(buf)) {
			resolved := windows.UTF16ToString(buf[:n])
			if unc, ok := strings.CutPrefix(resolved, `\\?\UNC\`); ok {
				return `\\` + unc, nil
			}
			if drive, ok := strings.CutPrefix(resolved, `\\?\`); ok && len(drive) >= 2 && drive[1] == ':' {
				return drive, nil
			}
			return resolved, nil
		}
		buf = make([]uint16, n+1)
	}
}

// dirLink makes link a link to the folder target. Windows lets a user make
// a symlink only with Developer Mode on or as an administrator (#973);
// without that it is a junction, which every user can make and every
// program follows as it does a symlink to a folder. A junction can't point
// at a network share: that is still the symlink's error.
func dirLink(target, link string) error {
	err := symlink(target, link)
	if err == nil || !errors.Is(err, windows.ERROR_PRIVILEGE_NOT_HELD) {
		return err
	}
	if jerr := Junction(target, link); jerr != nil {
		return err
	}
	return nil
}

// symlink is os.Symlink; a test has it refused as without Developer Mode.
var symlink = os.Symlink

// copyLink keeps a directory junction as a junction so the copy works
// without Developer Mode. Go reports junctions as irregular files.
func copyLink(src, dst string, info fs.FileInfo) error {
	target, err := os.Readlink(src)
	if err != nil {
		return err
	}
	if info.Mode()&fs.ModeIrregular != 0 {
		return Junction(target, dst)
	}
	return CopySymlink(target, dst, info)
}

// CopySymlink recreates a Windows symlink with the original type from Lstat.
// os.Symlink infers the type from the target, which may be copied later.
func CopySymlink(target, to string, fi fs.FileInfo) error {
	linkError := func(err error) error {
		return &os.LinkError{Op: "symlink", Old: target, New: to, Err: err}
	}
	name, err := windowsSymlinkPath(to)
	if err != nil {
		return linkError(err)
	}
	n, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return linkError(err)
	}
	oldname := filepath.FromSlash(target)
	if filepath.IsAbs(oldname) && len(oldname) >= 248 {
		oldname, err = windowsSymlinkPath(oldname)
		if err != nil {
			return linkError(err)
		}
	}
	o, err := windows.UTF16PtrFromString(oldname)
	if err != nil {
		return linkError(err)
	}
	var flags uint32
	if fi.Sys().(*syscall.Win32FileAttributeData).FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0 {
		flags |= windows.SYMBOLIC_LINK_FLAG_DIRECTORY
	}
	const allowUnprivilegedCreate = 0x2 // supported with Windows Developer Mode
	err = windows.CreateSymbolicLink(n, o, flags|allowUnprivilegedCreate)
	if err != nil {
		// As os.Symlink does, retry without the flag for older Windows builds.
		err = windows.CreateSymbolicLink(n, o, flags)
	}
	if err != nil {
		return linkError(err)
	}
	return nil
}

// Native link creation needs an absolute extended path to keep the long-path
// support os.Symlink provides. Relative targets must remain relative.
func windowsSymlinkPath(path string) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	if strings.HasPrefix(path, `\\?\`) || strings.HasPrefix(path, `\\.\`) {
		return path, nil
	}
	if strings.HasPrefix(path, `\\`) {
		return `\\?\UNC\` + path[2:], nil
	}
	return `\\?\` + path, nil
}

// Junction makes link a junction to the folder target: an empty folder
// given a mount-point reparse point. Nothing is left at link when it fails.
func Junction(target, link string) error {
	abs, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	if v := filepath.VolumeName(abs); len(v) != 2 || v[1] != ':' {
		return errors.New("a junction needs a local drive path: " + abs)
	}
	if err := os.Mkdir(link, 0o755); err != nil {
		return err
	}
	if err := setMountPoint(link, abs); err != nil {
		os.Remove(link)
		return err
	}
	return nil
}

func setMountPoint(dir, target string) error {
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	h, err := windows.CreateFile(p, windows.GENERIC_WRITE, 0, nil, windows.OPEN_EXISTING,
		windows.FILE_FLAG_OPEN_REPARSE_POINT|windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	sub := utf16.Encode([]rune(`\??\` + target))
	shown := utf16.Encode([]rune(target))
	// REPARSE_DATA_BUFFER, MountPointReparseBuffer: both names end in a NUL
	path := make([]uint16, 0, len(sub)+len(shown)+2)
	path = append(append(append(append(path, sub...), 0), shown...), 0)
	data := make([]byte, 8+2*len(path))
	binary.LittleEndian.PutUint16(data[0:], 0)
	binary.LittleEndian.PutUint16(data[2:], uint16(2*len(sub)))
	binary.LittleEndian.PutUint16(data[4:], uint16(2*(len(sub)+1)))
	binary.LittleEndian.PutUint16(data[6:], uint16(2*len(shown)))
	for i, c := range path {
		binary.LittleEndian.PutUint16(data[8+2*i:], c)
	}
	buf := make([]byte, 8+len(data))
	binary.LittleEndian.PutUint32(buf[0:], windows.IO_REPARSE_TAG_MOUNT_POINT)
	binary.LittleEndian.PutUint16(buf[4:], uint16(len(data)))
	copy(buf[8:], data)
	var n uint32
	return windows.DeviceIoControl(h, windows.FSCTL_SET_REPARSE_POINT, &buf[0], uint32(len(buf)), nil, 0, &n, nil)
}
