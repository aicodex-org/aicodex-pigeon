//go:build !windows

package provider

import "errors"

var errAICodexNotWindows = errors.New("Windows credential protection is unavailable on this platform")

func aicodexWindowsReadSecret() ([]byte, error) { return nil, errAICodexNotWindows }
func aicodexWindowsWriteSecret([]byte) error    { return errAICodexNotWindows }
func aicodexWindowsRemoveSecret() error         { return errAICodexNotWindows }
