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
	"errors"
	"net/url"
	"strings"
	"unsafe"

	"github.com/wailsapp/wails/v3/pkg/application"
)

type aicodexBrokerWindowCallbacks struct {
	expected   *url.URL
	onCallback func(string)
	onClose    func()
}

// Broker windows and their callbacks belong to the AppKit main thread.
var aicodexBrokerWindows = make(map[string]aicodexBrokerWindowCallbacks)

func (h *host) OpenAICodexBrokerWindow(id, startURL, callbackURL string, onCallback func(string), onClose func()) error {
	if h == nil || h.app == nil || id == "" || strings.ContainsRune(id, '\x00') || onCallback == nil || onClose == nil {
		return errors.New("invalid AICodex authorization window request")
	}
	start := aicodexBrokerHTTPSURL(startURL)
	expected := aicodexBrokerHTTPSURL(callbackURL)
	if !sameAICodexBrokerOrigin(start, expected) || expected.RawQuery != "" || expected.ForceQuery ||
		!strings.HasSuffix(start.EscapedPath(), "/api/oauth/aicodex-admin/desktop-authorize") ||
		!strings.HasSuffix(expected.EscapedPath(), "/oauth/aicodex-admin") {
		return errors.New("invalid AICodex authorization window URL")
	}
	return application.InvokeSyncWithError(func() error {
		if _, exists := aicodexBrokerWindows[id]; exists {
			return errors.New("AICodex authorization window is already open")
		}
		aicodexBrokerWindows[id] = aicodexBrokerWindowCallbacks{expected: expected, onCallback: onCallback, onClose: onClose}
		nativeID, nativeURL := C.CString(id), C.CString(startURL)
		defer C.free(unsafe.Pointer(nativeID))
		defer C.free(unsafe.Pointer(nativeURL))
		if C.pigeonOpenAICodexBrokerWindow(nativeID, nativeURL) == 0 {
			delete(aicodexBrokerWindows, id)
			return errors.New("could not open AICodex authorization window")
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
