//go:build darwin && cgo && !nogui

package gui

/*
#cgo LDFLAGS: -framework AppKit -framework WebKit
#include <stdlib.h>
int pigeonOpenAICodexBrokerWindow(const char *id, const char *url);
void pigeonCloseAICodexBrokerWindow(const char *id);
*/
import "C"

import (
	"context"
	"errors"
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// Broker windows and their callbacks belong to the AppKit main thread.
var aicodexBrokerWindows = make(map[string]aicodexBrokerWindowCallbacks)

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
		if _, exists := aicodexBrokerWindows[id]; exists {
			return errors.New("AICodex authorization window is already open")
		}
		aicodexBrokerWindows[id] = callbacks
		nativeID, nativeURL := C.CString(id), C.CString(startURL)
		defer C.free(unsafe.Pointer(nativeID))
		defer C.free(unsafe.Pointer(nativeURL))
		if C.pigeonOpenAICodexBrokerWindow(nativeID, nativeURL) == 0 {
			delete(aicodexBrokerWindows, id)
			return errAICodexBrokerWindow
		}
		return nil
	})
}

func (h *host) CloseAICodexBrokerWindow(id string) {
	application.InvokeSync(func() {
		if _, exists := aicodexBrokerWindows[id]; !exists {
			return
		}
		delete(aicodexBrokerWindows, id)
		nativeID := C.CString(id)
		defer C.free(unsafe.Pointer(nativeID))
		C.pigeonCloseAICodexBrokerWindow(nativeID)
	})
}

//export pigeonAICodexBrokerWantsCallback
func pigeonAICodexBrokerWantsCallback(id, raw *C.char) C.int {
	callbacks, exists := aicodexBrokerWindows[C.GoString(id)]
	if exists && matchesAICodexBrokerCallback(C.GoString(raw), callbacks.expected) {
		return 1
	}
	return 0
}

//export pigeonAICodexBrokerFinished
func pigeonAICodexBrokerFinished(nativeID, raw *C.char) {
	id := C.GoString(nativeID)
	callbacks, exists := aicodexBrokerWindows[id]
	if !exists {
		return
	}
	delete(aicodexBrokerWindows, id)
	if raw == nil {
		go callbacks.onClose()
		return
	}
	go callbacks.onCallback(C.GoString(raw))
}
