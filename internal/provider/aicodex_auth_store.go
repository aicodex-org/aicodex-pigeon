package provider

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os/exec"
	"runtime"

	"github.com/yetone/magpie/internal/proc"
	"github.com/yetone/magpie/internal/settings"
)

const aicodexKeychainService = "com.leagsoft.pigeon.aicodex-gateway"

type aicodexSystemCredentialStore struct{}

// Use a profile-specific slot, separate from other AICodex apps' or agents'
// credentials. The whole session is written atomically so a rotation cannot
// mix two accounts' tokens.
func aicodexKeychainAccount() string {
	digest := sha256.Sum256([]byte(settings.Dir()))
	return hex.EncodeToString(digest[:16])
}

func (aicodexSystemCredentialStore) load() (*aicodexCredential, error) {
	data, err := aicodexReadSecret()
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil
	case err != nil:
		return nil, err
	}
	var c aicodexCredential
	if json.Unmarshal(data, &c) != nil || c.validateConfiguration() != nil ||
		c.Generation == "" || c.Principal.Subject == "" || !aicodexTokenValue(c.Access) ||
		!aicodexTokenValue(c.Refresh) || c.Expires.IsZero() || c.RefreshAfter.IsZero() {
		return nil, errors.New("the stored AICodex sign-in is invalid; sign in again")
	}
	server, err := NormalizeAICodexServer(c.Server)
	if err != nil || c.Server != server {
		return nil, errors.New("the stored AICodex gateway does not match its sign-in")
	}
	return &c, nil
}

func (c *aicodexCredential) validateConfiguration() error {
	if c.Desktop != nil {
		return c.Desktop.validated()
	}
	return c.Config.validated()
}

func (aicodexSystemCredentialStore) save(c *aicodexCredential) error {
	data, err := json.Marshal(c)
	if err != nil {
		return errors.New("could not prepare the AICodex gateway credential")
	}
	return aicodexWriteSecret(data)
}

func (aicodexSystemCredentialStore) remove() error { return aicodexRemoveSecret() }

func aicodexReadSecret() ([]byte, error) {
	switch runtime.GOOS {
	case "darwin":
		return aicodexReadDarwinSecret()
	case "linux":
		return aicodexSecretTool("lookup", nil)
	case "windows":
		return aicodexWindowsReadSecret()
	default:
		return nil, errors.New("AICodex gateway requires a system credential store")
	}
}

func aicodexWriteSecret(data []byte) error {
	switch runtime.GOOS {
	case "darwin":
		return aicodexWriteDarwinSecret(data)
	case "linux":
		_, err := aicodexSecretTool("store", data)
		return err
	case "windows":
		return aicodexWindowsWriteSecret(data)
	default:
		return errors.New("AICodex gateway requires a system credential store")
	}
}

func aicodexRemoveSecret() error {
	switch runtime.GOOS {
	case "darwin":
		return aicodexRemoveDarwinSecret()
	case "linux":
		_, err := aicodexSecretTool("clear", nil)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	case "windows":
		return aicodexWindowsRemoveSecret()
	default:
		return errors.New("AICodex gateway requires a system credential store")
	}
}

// Linux requires Secret Service and secret-tool. A missing service or a
// locked/unavailable keyring is an explicit error, with no cleartext file.
func aicodexSecretTool(action string, data []byte) ([]byte, error) {
	tool, err := exec.LookPath("secret-tool")
	if err != nil {
		return nil, errors.New("AICodex gateway requires the Secret Service (secret-tool)")
	}
	ctx, cancel := context.WithTimeout(context.Background(), agyKeyWait)
	defer cancel()
	args := []string{action}
	if action == "store" {
		args = append(args, "--label=Pigeon AICodex gateway")
	}
	args = append(args, "service", aicodexKeychainService, "profile", aicodexKeychainAccount())
	cmd := proc.CommandContext(ctx, tool, args...)
	cmd.Stdin = bytes.NewReader(data)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err == nil {
		return bytes.TrimSpace(out), nil
	}
	var exit *exec.ExitError
	if action != "store" && errors.As(err, &exit) && exit.ExitCode() == 1 && stderr.Len() == 0 && ctx.Err() == nil {
		return nil, fs.ErrNotExist
	}
	return nil, errors.New("the Secret Service could not access the AICodex gateway credential")
}
