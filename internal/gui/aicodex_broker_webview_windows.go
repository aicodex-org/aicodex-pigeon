//go:build windows && !nogui

package gui

import (
	"runtime"
	"syscall"
	"unsafe"

	"github.com/wailsapp/go-webview2/pkg/combridge"
	"github.com/wailsapp/go-webview2/pkg/webview2"
	"github.com/wailsapp/go-webview2/webviewloader"
	"github.com/wailsapp/wails/v3/pkg/w32"
	"golang.org/x/sys/windows"
)

type brokerControllerCreated func(uintptr, *webview2.ICoreWebView2Controller)
type brokerNavigationStarting func(*webview2.ICoreWebView2NavigationStartingEventArgs)
type brokerNewWindow func(*webview2.ICoreWebView2NewWindowRequestedEventArgs)
type brokerPermission func(*webview2.ICoreWebView2PermissionRequestedEventArgs)
type brokerDownloadStarting func(*webview2.ICoreWebView2DownloadStartingEventArgs)
type brokerExternalScheme func(*webview2.ICoreWebView2LaunchingExternalUriSchemeEventArgs)

// combridge keeps the Go handlers alive until WebView2 releases their COM
// references, including when a window closes during asynchronous creation.
func init() {
	combridge.RegisterVTable[combridge.IUnknown, brokerControllerCreated]("{6C4819F3-C9B7-4260-8127-C9F5BDE7F68C}",
		func(this, status uintptr, controller *webview2.ICoreWebView2Controller) uintptr {
			combridge.Resolve[brokerControllerCreated](this)(status, controller)
			return 0
		})
	registerBrokerEvent[brokerNavigationStarting]("{9ADBE429-F36D-432B-9DDC-F8881FBD76E3}")
	registerBrokerEvent[brokerNewWindow]("{D4C185FE-C81C-4989-97AF-2D3FA7AB5651}")
	registerBrokerEvent[brokerPermission]("{15E1C6A3-C72A-4DF3-91D7-D097FBEC6B14}")
	registerBrokerEvent[brokerDownloadStarting]("{EFEDC989-C396-41CA-83F7-07F845A55724}")
	registerBrokerEvent[brokerExternalScheme]("{74F712E0-8165-43A9-A13F-0CCE597E75DF}")
}

func registerBrokerEvent[T ~func(*A), A any](iid string) {
	combridge.RegisterVTable[combridge.IUnknown, T](iid, func(this, _ uintptr, args *A) uintptr {
		combridge.Resolve[T](this)(args)
		return 0
	})
}

func addBrokerEvent[T any](view unsafe.Pointer, add webview2.ComProc, handler T) error {
	event := combridge.New[T](handler)
	defer event.Close()
	var token webview2.EventRegistrationToken
	return brokerHRESULT(add.Call(uintptr(view), event.Ref(), uintptr(unsafe.Pointer(&token))))
}

func brokerHRESULT(hr, _ uintptr, _ error) error {
	if int32(hr) < 0 {
		return syscall.Errno(uint32(hr))
	}
	return nil
}

// WebView2 passes BOOL, enums and HWND by value. The v1.0.23 generated
// setters pass their addresses, which would also enable a setting set to false.
func putBrokerValue[T any](object *T, method webview2.ComProc, value uintptr) error {
	return brokerHRESULT(method.Call(uintptr(unsafe.Pointer(object)), value))
}

func releaseBrokerCOM[T any](object *T) {
	combridge.IUnknownFromPointer(unsafe.Pointer(object)).Release()
}

func (b *windowsBrokerWindow) EnvironmentCompleted(status webviewloader.HRESULT, env *webviewloader.ICoreWebView2Environment) webviewloader.HRESULT {
	if b.closing {
		b.creationFinished()
		return 0
	}
	if status < 0 || env == nil {
		b.failed(syscall.Errno(uint32(status)))
	} else if err := b.createPrivateController(env); err != nil {
		b.failed(err)
	} else {
		return 0 // controllerCreated owns completion from here.
	}
	b.creationFinished()
	return 0
}

// ICoreWebView2Environment10 inherits the twenty IUnknown and Environment1–9
// slots. The generated v1.0.23 extension vtable omits its inherited methods.
type brokerEnvironment10 struct {
	table *struct {
		inherited        [20]webview2.ComProc
		createOptions    webview2.ComProc
		createController webview2.ComProc
	}
}

func (b *windowsBrokerWindow) createPrivateController(env *webviewloader.ICoreWebView2Environment) error {
	iid, _ := windows.GUIDFromString("{EE0EB9DF-6F12-46CE-B53F-3F47B9C928E0}")
	var unknown *combridge.IUnknownImpl
	if err := env.QueryInterface(&iid, &unknown); err != nil {
		return err
	}
	defer unknown.Release()
	extended := (*brokerEnvironment10)(unsafe.Pointer(unknown))
	var options *webview2.ICoreWebView2ControllerOptions
	if err := brokerHRESULT(extended.table.createOptions.Call(uintptr(unsafe.Pointer(extended)), uintptr(unsafe.Pointer(&options)))); err != nil {
		return err
	}
	defer releaseBrokerCOM(options)
	if err := putBrokerValue(options, options.Vtbl.PutIsInPrivateModeEnabled, 1); err != nil {
		return err
	}
	created := combridge.New[brokerControllerCreated](b.controllerCreated)
	defer created.Close()
	return brokerHRESULT(extended.table.createController.Call(uintptr(unsafe.Pointer(extended)), uintptr(b.hwnd), uintptr(unsafe.Pointer(options)), created.Ref()))
}

func (b *windowsBrokerWindow) controllerCreated(status uintptr, controller *webview2.ICoreWebView2Controller) {
	defer b.creationFinished()
	if b.closing {
		return
	}
	if int32(status) < 0 || controller == nil {
		b.failed(syscall.Errno(uint32(status)))
		return
	}
	controller.AddRef()
	b.controller = controller
	view, err := controller.GetCoreWebView2()
	if err != nil {
		b.failed(err)
		return
	}
	defer releaseBrokerCOM(view)
	if err := b.prepareView(view); err != nil {
		b.failed(err)
		return
	}
	if err := view.Navigate(b.startURL); err != nil {
		b.failed(err)
		return
	}
	w32.ShowWindow(b.hwnd, w32.SW_SHOWNORMAL)
	w32.SetForegroundWindow(b.hwnd)
	b.signalReady(nil)
}

func (b *windowsBrokerWindow) prepareView(view *webview2.ICoreWebView2) error {
	settings, err := view.GetSettings()
	if err != nil {
		return err
	}
	defer releaseBrokerCOM(settings)
	for _, disable := range []webview2.ComProc{settings.Vtbl.PutIsWebMessageEnabled, settings.Vtbl.PutAreHostObjectsAllowed,
		settings.Vtbl.PutAreDevToolsEnabled, settings.Vtbl.PutAreDefaultContextMenusEnabled} {
		if err := putBrokerValue(settings, disable, 0); err != nil {
			return err
		}
	}
	native := unsafe.Pointer(view)
	if err := addBrokerEvent(native, view.Vtbl.AddNavigationStarting, b.navigation(true)); err != nil {
		return err
	}
	if err := addBrokerEvent(native, view.Vtbl.AddFrameNavigationStarting, b.navigation(false)); err != nil {
		return err
	}
	if err := addBrokerEvent(native, view.Vtbl.AddNewWindowRequested, brokerNewWindow(func(args *webview2.ICoreWebView2NewWindowRequestedEventArgs) {
		_ = putBrokerValue(args, args.Vtbl.PutHandled, 1)
	})); err != nil {
		return err
	}
	if err := addBrokerEvent(native, view.Vtbl.AddPermissionRequested, brokerPermission(func(args *webview2.ICoreWebView2PermissionRequestedEventArgs) {
		_ = putBrokerValue(args, args.Vtbl.PutState, 2) // COREWEBVIEW2_PERMISSION_STATE_DENY
	})); err != nil {
		return err
	}
	// ICoreWebView2_4::add_DownloadStarting. The regular download folder
	// would be outside the authorization window's private profile.
	const downloadStarting = 75
	if err := addBrokerExtensionEvent(native, "{20D02D59-6DF2-42DC-BD06-F98A694B1302}", downloadStarting, brokerDownloadStarting(func(args *webview2.ICoreWebView2DownloadStartingEventArgs) {
		_ = putBrokerValue(args, args.Vtbl.PutCancel, 1)
	})); err != nil {
		return err
	}
	// ICoreWebView2_18::add_LaunchingExternalUriScheme. Cancel the OS
	// handoff itself, in addition to denying non-HTTPS navigation.
	const launchingExternalScheme = 117
	if err := addBrokerExtensionEvent(native, "{7A626017-28BE-49B2-B865-3BA2B3522D90}", launchingExternalScheme, brokerExternalScheme(func(args *webview2.ICoreWebView2LaunchingExternalUriSchemeEventArgs) {
		_ = putBrokerValue(args, args.Vtbl.PutCancel, 1)
	})); err != nil {
		return err
	}
	if err := b.resize(); err != nil {
		return err
	}
	return putBrokerValue(b.controller, b.controller.Vtbl.PutIsVisible, 1)
}

// The generated extension vtables omit inherited methods. The slot is the
// index in the complete COM vtable, including the inherited methods.
func addBrokerExtensionEvent[T any](view unsafe.Pointer, guid string, slot uintptr, handler T) error {
	iid, _ := windows.GUIDFromString(guid)
	var extended *combridge.IUnknownImpl
	if err := combridge.IUnknownFromPointer(view).QueryInterface(&iid, &extended); err != nil {
		return err
	}
	defer extended.Release()
	native := unsafe.Pointer(extended)
	return addBrokerEvent(native, webview2.ComProc(comMethod(native, slot)), handler)
}

func (b *windowsBrokerWindow) navigation(mainFrame bool) brokerNavigationStarting {
	return func(args *webview2.ICoreWebView2NavigationStartingEventArgs) {
		// get_Uri takes an LPWSTR* output. The generated GetUri passes a nil LPWSTR.
		var uri *uint16
		err := brokerHRESULT(args.Vtbl.GetUri.Call(uintptr(unsafe.Pointer(args)), uintptr(unsafe.Pointer(&uri))))
		var raw string
		if uri != nil {
			raw = windows.UTF16PtrToString(uri)
			windows.CoTaskMemFree(unsafe.Pointer(uri))
		}
		allow, complete := b.navigationPolicy(raw, mainFrame)
		if !b.closing && err == nil && allow {
			return
		}
		if err := putBrokerValue(args, args.Vtbl.PutCancel, 1); err != nil {
			if !b.closing {
				b.dismiss()
				go b.onClose()
			}
			return
		}
		if !b.closing && complete && err == nil {
			b.dismiss()
			go b.onCallback(raw)
		}
	}
}

func (b *windowsBrokerWindow) resize() error {
	rect := w32.GetClientRect(b.hwnd)
	// The Windows ARM64 ABI passes a 16-byte RECT in two registers. Windows
	// x64 passes a pointer to the caller's copy of the same by-value struct.
	if runtime.GOARCH == "arm64" {
		words := (*[2]uint64)(unsafe.Pointer(rect))
		return brokerHRESULT(b.controller.Vtbl.PutBounds.Call(uintptr(unsafe.Pointer(b.controller)), uintptr(words[0]), uintptr(words[1])))
	}
	return b.controller.PutBounds(webview2.RECT{Left: rect.Left, Top: rect.Top, Right: rect.Right, Bottom: rect.Bottom})
}
