//go:build windows && !nogui

package gui

import (
	"runtime"
	"syscall"
	"testing"
	"time"

	"github.com/wailsapp/go-webview2/webviewloader"
	"github.com/wailsapp/wails/v3/pkg/w32"
	"golang.org/x/sys/windows"
)

func TestAICodexWindowsDesktopHasBrokerWindow(t *testing.T) {
	if _, ok := Windows((*host)(nil)).(aicodexBrokerWindowHost); !ok {
		t.Fatal("Windows desktop falls back to Pigeon discovery instead of opening the authorization window")
	}
}

// Navigate the actual WebView2 directly to the registered callback. No
// identity service or credentials are needed to exercise the native events.
func TestAICodexWindowsWebViewInterceptsCallback(t *testing.T) {
	version, err := webviewloader.GetAvailableCoreWebView2BrowserVersionString("")
	if err != nil {
		t.Fatal(err)
	}
	if version == "" {
		t.Skip("Microsoft Edge WebView2 Runtime unavailable")
	}
	// The external URI cancellation event was released with Runtime 114.
	supported, err := webviewloader.CompareBrowserVersions(version, "114.0.1823.32")
	if err != nil {
		t.Fatal(err)
	}
	if supported < 0 {
		t.Skipf("Microsoft Edge WebView2 Runtime %s is too old for the sign-in window", version)
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil && err != syscall.Errno(1) {
		t.Fatal(err)
	}
	defer windows.CoUninitialize()
	const callback = "https://127.0.0.1/tenant/oauth/aicodex-admin"
	const target = callback + "?code=fixture&state=fixture"
	ready, result := make(chan error, 1), make(chan string, 2)
	b := &windowsBrokerWindow{id: "native-test", startURL: target, ready: ready,
		aicodexBrokerWindowCallbacks: aicodexBrokerWindowCallbacks{
			expected: aicodexBrokerHTTPSURL(callback), onCallback: func(raw string) { result <- raw }, onClose: func() { result <- "closed" },
		},
	}
	if err := b.open(0); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(30 * time.Second)
	for b.hwnd != 0 && time.Now().Before(deadline) {
		var msg w32.MSG
		if w32.PeekMessage(&msg, 0, 0, 0, w32.PM_REMOVE) {
			w32.TranslateMessage(&msg)
			w32.DispatchMessage(&msg)
		} else {
			time.Sleep(5 * time.Millisecond)
		}
	}
	if b.hwnd != 0 {
		w32.DestroyWindow(b.hwnd)
		t.Fatal("WebView2 did not intercept the callback and close its window")
	}
	if err := <-ready; err != nil {
		t.Fatal(err)
	}
	select {
	case raw := <-result:
		if raw != target {
			t.Fatalf("WebView2 finished with %q", raw)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("closed without delivering the callback")
	}
}
