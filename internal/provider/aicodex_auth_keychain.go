package provider

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/yetone/magpie/internal/proc"
	"github.com/yetone/magpie/internal/settings"
)

// security -i reads at most 4096 bytes per line. Keep a short wrapping key
// in Keychain and write the whole sealed session atomically, including when
// the CLI is built with CGO disabled.
const (
	aicodexSealedKeyPrefix = "pigeon-sealed-v1:"
	aicodexSealedSizeLimit = 1 << 20
)

func aicodexDarwinSecretPath() string {
	return filepath.Join(settings.Dir(), "aicodex-gateway.keychain-sealed")
}

func aicodexDarwinKeychainValue(account string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), keychainWait)
	defer cancel()
	out, err := proc.CommandContext(ctx, "security", "find-generic-password", "-s", aicodexKeychainService, "-a", account, "-w").Output()
	if err != nil {
		return "", keychainError(ctx, err)
	}
	return string(bytes.TrimSpace(out)), nil
}

func aicodexReadDarwinSecret() ([]byte, error) {
	account := aicodexKeychainAccount()
	value, err := aicodexDarwinKeychainValue(account)
	if err != nil {
		return nil, err
	}
	return aicodexOpenDarwinSecret(value, aicodexDarwinSecretPath(), account)
}

func aicodexOpenDarwinSecret(value, path, account string) ([]byte, error) {
	key, sealed := strings.CutPrefix(value, aicodexSealedKeyPrefix)
	if !sealed {
		// Accept the earlier base64 Keychain value until the next save.
		data, err := base64.StdEncoding.DecodeString(value)
		if err != nil {
			return nil, errors.New("macOS Keychain returned an invalid AICodex gateway credential")
		}
		return data, nil
	}
	aead, err := aicodexDarwinCipher(key)
	if err != nil {
		return nil, err
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, errors.New("could not read the sealed AICodex gateway credential")
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, aicodexSealedSizeLimit+1))
	if err != nil || len(data) > aicodexSealedSizeLimit {
		return nil, errors.New("could not read the sealed AICodex gateway credential")
	}
	opened, err := aead.Open(nil, nil, data, []byte(account))
	if err != nil {
		return nil, errors.New("could not unlock the sealed AICodex gateway credential")
	}
	return opened, nil
}

func aicodexDarwinCipher(key string) (cipher.AEAD, error) {
	raw, err := base64.StdEncoding.DecodeString(key)
	if err != nil || len(raw) != 32 {
		return nil, errors.New("macOS Keychain returned an invalid AICodex gateway wrapping key")
	}
	block, err := aes.NewCipher(raw)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}

func aicodexWriteDarwinSecret(data []byte) error {
	account := aicodexKeychainAccount()
	value, err := aicodexDarwinKeychainValue(account)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	key, sealed := strings.CutPrefix(value, aicodexSealedKeyPrefix)
	if !sealed {
		raw := make([]byte, 32)
		if _, err := rand.Read(raw); err != nil {
			return errors.New("could not prepare a macOS Keychain wrapping key")
		}
		key = base64.StdEncoding.EncodeToString(raw)
	}
	aead, err := aicodexDarwinCipher(key)
	if err != nil {
		return err
	}
	if len(data) > aicodexSealedSizeLimit-aead.Overhead() {
		return errors.New("the AICodex gateway credential is too large")
	}
	// On the first save or migration, the old Keychain value is still
	// readable until the sealed session is ready for the new key.
	if err := writePrivateQuiet(aicodexDarwinSecretPath(), aead.Seal(nil, nil, data, []byte(account))); err != nil {
		return errors.New("could not save the sealed AICodex gateway credential")
	}
	if sealed {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), keychainWait)
	defer cancel()
	cmd := proc.CommandContext(ctx, "security", "-i")
	// The wrapping key is passed through stdin, outside the argument list.
	value = aicodexSealedKeyPrefix + key
	cmd.Stdin = strings.NewReader(fmt.Sprintf("add-generic-password -U -s '%s' -a '%s' -w '%s'\n",
		aicodexKeychainService, account, value))
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil || strings.TrimSpace(stderr.String()) != "" {
		return errors.New("macOS Keychain did not save the AICodex gateway wrapping key")
	}
	if persisted, err := aicodexDarwinKeychainValue(account); err != nil || persisted != value {
		return errors.New("could not verify the AICodex gateway wrapping key in macOS Keychain")
	}
	return nil
}

func aicodexRemoveDarwinSecret() error {
	if err := (securityKeychain{}).Remove(aicodexKeychainService, aicodexKeychainAccount()); err != nil {
		return err
	}
	if err := os.Remove(aicodexDarwinSecretPath()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return errors.New("could not remove the sealed AICodex gateway credential")
	}
	return nil
}
