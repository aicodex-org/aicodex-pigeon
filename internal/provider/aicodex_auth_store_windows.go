package provider

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"unsafe"

	"github.com/yetone/magpie/internal/settings"
	"golang.org/x/sys/windows"
)

// DPAPI protects one complete session for this Windows user. Generic
// Credential Manager items cannot hold the two JWTs and endpoint metadata in
// one blob, and updating several items would split refresh-token rotation.
func aicodexWindowsSecretPath() string {
	return filepath.Join(settings.Dir(), "aicodex-gateway.dpapi")
}

func aicodexWindowsReadSecret() ([]byte, error) {
	encrypted, err := os.ReadFile(aicodexWindowsSecretPath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fs.ErrNotExist
	}
	if err != nil || len(encrypted) == 0 {
		return nil, errors.New("could not read the AICodex gateway credential")
	}
	in := windows.DataBlob{Size: uint32(len(encrypted)), Data: &encrypted[0]}
	var out windows.DataBlob
	if windows.CryptUnprotectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out) != nil {
		return nil, errors.New("Windows could not unlock the AICodex gateway credential")
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	return append([]byte(nil), unsafe.Slice(out.Data, out.Size)...), nil
}

func aicodexWindowsWriteSecret(data []byte) error {
	if len(data) == 0 {
		return errors.New("the AICodex gateway credential is empty")
	}
	in := windows.DataBlob{Size: uint32(len(data)), Data: &data[0]}
	var out windows.DataBlob
	if windows.CryptProtectData(&in, nil, nil, 0, nil, windows.CRYPTPROTECT_UI_FORBIDDEN, &out) != nil {
		return errors.New("Windows could not protect the AICodex gateway credential")
	}
	defer windows.LocalFree(windows.Handle(unsafe.Pointer(out.Data)))
	if writePrivateQuiet(aicodexWindowsSecretPath(), unsafe.Slice(out.Data, out.Size)) != nil {
		return errors.New("Windows did not save the AICodex gateway credential")
	}
	return nil
}

func aicodexWindowsRemoveSecret() error {
	if err := os.Remove(aicodexWindowsSecretPath()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return errors.New("Windows did not remove the AICodex gateway credential")
	}
	return nil
}
