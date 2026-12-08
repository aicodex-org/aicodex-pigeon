//go:build linux && !android && cgo && !nogui

package gui

import "testing"

func TestAICodexLinuxDesktopHasBrokerWindow(t *testing.T) {
	if _, ok := Windows((*host)(nil)).(aicodexBrokerWindowHost); !ok {
		t.Fatal("Linux desktop uses Pigeon discovery instead of opening the authorization window")
	}
}
