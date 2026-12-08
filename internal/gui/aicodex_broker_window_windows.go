//go:build windows && !nogui

package gui

import (
	"context"
	"errors"
	"log"
	"os"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/wailsapp/go-webview2/pkg/webview2"
	"github.com/wailsapp/go-webview2/webviewloader"
	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/w32"
	"golang.org/x/sys/windows"
)

const brokerWindowClass = "LeagsoftPigeonAICodexSignIn"

var errBrokerWebView = errors.New("Could not open the AICodex sign-in window. Check the Microsoft Edge WebView2 Runtime and try again.")
var errBrokerWebViewOutdated = errors.New("Update the Microsoft Edge WebView2 Runtime to sign in to AICodex Gateway.")

// The Win32 message loop owns the windows and all WebView2 COM objects.
// The remote login page gets its own controller without the Wails bridge.
var brokerWindows = make(map[w32.HWND]*windowsBrokerWindow)

type windowsBrokerWindow struct {
	aicodexBrokerWindowCallbacks
	id         string
	startURL   string
	dataFolder string
	hwnd       w32.HWND
	controller *webview2.ICoreWebView2Controller
	ready      chan error
	creating   bool
	closing    bool
}

func (h *host) OpenAICodexBrokerWindow(ctx context.Context, id, startURL, callbackURL string, onCallback func(string), onClose func()) error {
	if h == nil || h.app == nil {
		return errors.New("invalid AICodex authorization window request")
	}
	callbacks, err := newAICodexBrokerWindowCallbacks(id, startURL, callbackURL, onCallback, onClose)
	if err != nil {
		return err
	}
	ready := make(chan error, 1)
	b := &windowsBrokerWindow{aicodexBrokerWindowCallbacks: callbacks, id: id, startURL: startURL, ready: ready}
	err = application.InvokeSyncWithError(func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		var owner w32.HWND
		if h.main != nil {
			owner = w32.HWND(uintptr(h.main.NativeWindow()))
		}
		return b.open(owner)
	})
	if err != nil {
		return err
	}
	// WebView2 delivers its creation callbacks on the UI thread. Only the
	// HTTP handler waits, so the main message loop can keep dispatching them.
	select {
	case err := <-ready:
		return err
	case <-ctx.Done():
		h.CloseAICodexBrokerWindow(id)
		return ctx.Err()
	}
}

func (h *host) CloseAICodexBrokerWindow(id string) {
	application.InvokeSync(func() {
		for _, b := range brokerWindows {
			if b.id == id {
				b.dismiss()
				return
			}
		}
	})
}

var registerBrokerWindow = sync.OnceValues(func() (w32.HINSTANCE, error) {
	instance := w32.GetModuleHandle("")
	class := w32.WNDCLASSEX{
		Instance: instance, ClassName: w32.MustStringToUTF16Ptr(brokerWindowClass),
		WndProc: syscall.NewCallback(aicodexBrokerWndProc), Cursor: w32.LoadCursorWithResourceID(0, uint16(w32.IDC_ARROW)),
	}
	class.Size = uint32(unsafe.Sizeof(class))
	if instance == 0 || w32.RegisterClassEx(&class) == 0 {
		return 0, windows.GetLastError()
	}
	return instance, nil
})

func (b *windowsBrokerWindow) open(owner w32.HWND) error {
	instance, err := registerBrokerWindow()
	if err != nil {
		log.Printf("AICodex sign-in window registration: %v", err)
		return errBrokerWebView
	}
	b.hwnd = w32.CreateWindowEx(0, w32.MustStringToUTF16Ptr(brokerWindowClass), w32.MustStringToUTF16Ptr("AICodex Gateway"),
		w32.WS_OVERLAPPEDWINDOW, w32.CW_USEDEFAULT, w32.CW_USEDEFAULT, 880, 740, owner, 0, instance, nil)
	if b.hwnd == 0 {
		return errBrokerWebView
	}
	brokerWindows[b.hwnd] = b
	b.dataFolder, err = os.MkdirTemp("", "pigeon-oidc-webview2-")
	if err == nil {
		b.creating = true
		err = webviewloader.CreateCoreWebView2EnvironmentWithOptions(b, webviewloader.WithUserDataFolder(b.dataFolder))
	}
	if err != nil {
		b.creationFinished()
		b.failed(err)
		return errBrokerWebView
	}
	return nil
}

func (b *windowsBrokerWindow) creationFinished() {
	b.creating = false
	b.cleanDataIfClosed()
}

func (b *windowsBrokerWindow) cleanDataIfClosed() {
	if b.hwnd == 0 && !b.creating && b.dataFolder != "" {
		go removeBrokerDataFolder(b.dataFolder)
		b.dataFolder = ""
	}
}

func (b *windowsBrokerWindow) signalReady(err error) {
	if b.ready != nil {
		b.ready <- err
		b.ready = nil
	}
}

func (b *windowsBrokerWindow) failed(err error) {
	// COM status is useful for troubleshooting. URLs and authorization
	// responses must stay out of both logs and the page API.
	log.Printf("AICodex sign-in WebView2 initialization: %v", err)
	var status syscall.Errno
	if errors.As(err, &status) && uint32(status) == uint32(windows.E_NOINTERFACE) {
		b.signalReady(errBrokerWebViewOutdated)
	} else {
		b.signalReady(errBrokerWebView)
	}
	b.dismiss()
}

func (b *windowsBrokerWindow) dismiss() {
	if !b.closing && b.hwnd != 0 {
		b.closing = true
		// Closing a controller inside a WebView2 event is reentrant.
		w32.PostMessage(b.hwnd, w32.WM_CLOSE, 0, 0)
	}
}

func aicodexBrokerWndProc(hwnd w32.HWND, msg uint32, wp, lp uintptr) uintptr {
	if b := brokerWindows[hwnd]; b != nil {
		switch msg {
		case w32.WM_SIZE:
			if b.controller != nil {
				_ = b.resize()
			}
		case w32.WM_SETFOCUS:
			if b.controller != nil {
				_ = putBrokerValue(b.controller, b.controller.Vtbl.MoveFocus, 0)
			}
		case w32.WM_DESTROY:
			delete(brokerWindows, hwnd)
			b.hwnd = 0
			userClosed := !b.closing
			b.closing = true
			if b.controller != nil {
				_ = b.controller.Close()
				releaseBrokerCOM(b.controller)
				b.controller = nil
			}
			b.cleanDataIfClosed()
			b.signalReady(errBrokerWebView)
			if userClosed {
				go b.onClose()
			}
		}
	}
	return w32.DefWindowProc(hwnd, msg, wp, lp)
}

// WebView2 can hold files briefly after its last controller closes. Each
// attempt owns this temporary directory and its InPrivate session.
func removeBrokerDataFolder(folder string) {
	for i := 0; i < 20; i++ {
		if err := os.RemoveAll(folder); err == nil {
			return
		}
		time.Sleep(250 * time.Millisecond)
	}
	log.Print("AICodex sign-in: WebView2 still holds its temporary data folder")
}
