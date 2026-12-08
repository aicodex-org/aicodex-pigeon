//go:build linux && !android && cgo && !nogui

package gui

/*
#cgo gtk3 pkg-config: gtk+-3.0 webkit2gtk-4.1
#cgo !gtk3 pkg-config: gtk4 webkitgtk-6.0
#include <stdlib.h>
#include "aicodex_broker_window_linux.h"
*/
import "C"

import (
	"context"
	"errors"
	"strings"
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/application"
)

var _ aicodexBrokerWindowHost = (*host)(nil)

type linuxBrokerWindow struct {
	aicodexBrokerWindowCallbacks
	native *C.PigeonLinuxBrokerWindow
}

// GTK and its signal handlers access this map on the application thread.
var linuxBrokerWindows = make(map[string]linuxBrokerWindow)

func (h *host) OpenAICodexBrokerWindow(ctx context.Context, id, startURL, callbackURL string, onCallback func(string), onClose func()) error {
	if h == nil || h.app == nil {
		return errors.New("invalid AICodex authorization window request")
	}
	callbacks, err := newAICodexBrokerWindowCallbacks(id, startURL, callbackURL, onCallback, onClose)
	if err != nil {
		return err
	}
	return application.InvokeSyncWithError(func() error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, exists := linuxBrokerWindows[id]; exists {
			return errors.New("AICodex authorization window is already open")
		}
		var owner unsafe.Pointer
		if h.main != nil {
			owner = h.main.NativeWindow()
		}
		nativeID, nativeURL := C.CString(id), C.CString(startURL)
		defer C.free(unsafe.Pointer(nativeID))
		defer C.free(unsafe.Pointer(nativeURL))
		window := C.pigeonLinuxBrokerCreate(owner, nativeID)
		if window == nil {
			return errAICodexBrokerWindow
		}
		linuxBrokerWindows[id] = linuxBrokerWindow{aicodexBrokerWindowCallbacks: callbacks, native: window}
		C.pigeonLinuxBrokerShow(window, nativeURL)
		return nil
	})
}

func (h *host) CloseAICodexBrokerWindow(id string) {
	application.InvokeSync(func() {
		if window, exists := linuxBrokerWindows[id]; exists {
			delete(linuxBrokerWindows, id)
			C.pigeonLinuxBrokerClose(window.native)
		}
	})
}

//export pigeonLinuxBrokerNavigation
func pigeonLinuxBrokerNavigation(id, raw *C.char, frame C.int) C.int {
	window, exists := linuxBrokerWindows[C.GoString(id)]
	if !exists {
		return C.PIGEON_BROKER_BLOCK
	}
	destination := C.GoString(raw)
	if frame != C.PIGEON_BROKER_UNKNOWN_FRAME {
		allow, complete := window.navigationPolicy(destination, frame == C.PIGEON_BROKER_MAIN_FRAME)
		switch {
		case complete:
			return C.PIGEON_BROKER_COMPLETE
		case allow:
			return C.PIGEON_BROKER_ALLOW
		default:
			return C.PIGEON_BROKER_BLOCK
		}
	}
	// Older WebKitGTK versions don't identify the target frame on a
	// navigation action. The main load and response signals do.
	withoutFragment, _, _ := strings.Cut(destination, "#")
	if aicodexBrokerHTTPSURL(withoutFragment) != nil || destination == "about:blank" {
		return C.PIGEON_BROKER_ALLOW
	}
	return C.PIGEON_BROKER_BLOCK
}

//export pigeonLinuxBrokerFinished
func pigeonLinuxBrokerFinished(id, raw *C.char) {
	attempt := C.GoString(id)
	window, exists := linuxBrokerWindows[attempt]
	if !exists {
		return
	}
	delete(linuxBrokerWindows, attempt)
	if raw == nil {
		go window.onClose()
		return
	}
	go window.onCallback(C.GoString(raw))
}
