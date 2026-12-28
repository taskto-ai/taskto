package main

import (
	"errors"
	"fmt"
	"os"
	"sync/atomic"
	"syscall"
	"unsafe"

	"github.com/wailsapp/go-webview2/pkg/edge"
	"golang.org/x/sys/windows"
)

const (
	wmDestroy   = 0x0002
	wmMove      = 0x0003
	wmSize      = 0x0005
	wmSetFocus  = 0x0007
	wmCommand   = 0x0111
	wmRaise     = 0x8001
	wmFinish    = 0x8002
	wmOffer     = 0x8003
	wmOpen      = 0x8004
	wmRun       = 0x8005
	swRestore   = 9
	swShow      = 5
	swHide      = 0
	windowStyle = 0x00CF0000
	useDefault  = 0x80000000
	appIcon     = 3
	controlItem = 1
	signInItem  = 2
	noInterface = 0x80004002

	failedBit     = 0x80000000
	messageFailed = 0xFFFFFFFF

	comAlreadyStarted = syscall.Errno(1)
)

var (
	user32           = windows.NewLazySystemDLL("user32.dll")
	registerClass    = user32.NewProc("RegisterClassExW")
	createWindow     = user32.NewProc("CreateWindowExW")
	defWindowProc    = user32.NewProc("DefWindowProcW")
	destroyWindow    = user32.NewProc("DestroyWindow")
	postQuit         = user32.NewProc("PostQuitMessage")
	postMessage      = user32.NewProc("PostMessageW")
	getMessage       = user32.NewProc("GetMessageW")
	translateMessage = user32.NewProc("TranslateMessage")
	dispatchMessage  = user32.NewProc("DispatchMessageW")
	showWindow       = user32.NewProc("ShowWindow")
	isIconic         = user32.NewProc("IsIconic")
	setForeground    = user32.NewProc("SetForegroundWindow")
	loadCursor       = user32.NewProc("LoadCursorW")
	loadIcon         = user32.NewProc("LoadIconW")
	createMenu       = user32.NewProc("CreateMenu")
	appendMenu       = user32.NewProc("AppendMenuW")
	getMenu          = user32.NewProc("GetMenu")
	drawMenuBar      = user32.NewProc("DrawMenuBar")
)

type windowClass struct {
	size, style                        uint32
	proc                               uintptr
	classExtra, windowExtra            int32
	instance, icon, cursor, background windows.Handle
	menuName, className                *uint16
	smallIcon                          windows.Handle
}

type message struct {
	window  uintptr
	id      uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	x, y    int32
	private uint32
}

var hosted struct {
	window atomic.Uintptr
	page   *edge.Chromium
	view   *comView
	kept   []*comHandler
	frame  frameControl

	offered atomic.Bool
	next    atomic.Pointer[string]
	script  atomic.Pointer[string]
}

const (
	viewNavigationStarting      = 7
	viewFrameNavigationStarting = 17
	viewNewWindowRequested      = 44

	argsAddress          = 3
	navigationAsked      = 4
	navigationCancel     = 8
	newWindowHandled     = 6
	newWindowAsked       = 8
	lastViewMethod       = viewNewWindowRequested
	lastNavigationMethod = navigationCancel
)

type comView struct{ methods *[lastViewMethod + 1]uintptr }

type comArgs struct {
	methods *[lastNavigationMethod + 1]uintptr
}

func failed(result uintptr) bool { return result&failedBit != 0 }

func (a *comArgs) call(method int, value uintptr) bool {
	result, _, _ := syscall.SyscallN(a.methods[method], uintptr(unsafe.Pointer(a)), value)
	return !failed(result)
}

func (a *comArgs) address() (string, bool) {
	var text *uint16
	if !a.call(argsAddress, uintptr(unsafe.Pointer(&text))) || text == nil {
		return "", false
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(text))
	return windows.UTF16PtrToString(text), true
}

func (a *comArgs) asked(method int) bool {
	var yes int32
	return a.call(method, uintptr(unsafe.Pointer(&yes))) && yes != 0
}

type comHandler struct {
	methods *[4]uintptr
	handle  func(*comArgs)
}

var comHandlerMethods = [4]uintptr{
	windows.NewCallback(func(_ *comHandler, _, _ uintptr) uintptr { return noInterface }),
	windows.NewCallback(func(*comHandler) uintptr { return 1 }),
	windows.NewCallback(func(*comHandler) uintptr { return 1 }),
	windows.NewCallback(func(h *comHandler, _ uintptr, args *comArgs) uintptr { h.handle(args); return 0 }),
}

func (v *comView) on(method int, handle func(*comArgs)) error {
	handler := &comHandler{methods: &comHandlerMethods, handle: handle}
	hosted.kept = append(hosted.kept, handler)
	var token int64
	result, _, _ := syscall.SyscallN(v.methods[method], uintptr(unsafe.Pointer(v)), uintptr(unsafe.Pointer(handler)), uintptr(unsafe.Pointer(&token)))
	if failed(result) {
		return fmt.Errorf("the taskto window can't be kept on its server: %#x", result)
	}
	return nil
}

func keepInside(policy windowPolicy) func(*comArgs) {
	return func(args *comArgs) {
		address, ok := args.address()
		if ok && policy.stays(address) {
			return
		}
		if !args.call(navigationCancel, 1) {
			windows.Exit(1)
		}
		if ok && args.asked(navigationAsked) {
			openOutside(address)
		}
	}
}

func openHere(policy windowPolicy, load func(string)) func(*comArgs) {
	return func(args *comArgs) {
		if !args.call(newWindowHandled, 1) {
			windows.Exit(1)
		}
		address, ok := args.address()
		if !ok {
			return
		}
		if policy.replacesPage(address) {
			load(address)
		} else if args.asked(newWindowAsked) {
			openOutside(address)
		}
	}
}

func openOutside(address string) {
	if !opensOutside(address) {
		return
	}
	if target, err := windows.UTF16PtrFromString(address); err == nil {
		_ = windows.ShellExecute(0, windows.StringToUTF16Ptr("open"), target, nil, nil, windows.SW_SHOWNORMAL)
	}
}

func raiseWindow() { post(wmRaise) }

func closeWindow() { post(wmFinish) }

func openInWindow(address string) {
	hosted.next.Store(&address)
	post(wmOpen)
}

func runInWindow(script string) {
	hosted.script.Store(&script)
	post(wmRun)
}

func offerSignIn() {
	hosted.offered.Store(true)
	post(wmOffer)
}

func post(id uintptr) {
	if window := hosted.window.Load(); window != 0 {
		_, _, _ = postMessage.Call(window, id, 0, 0)
	}
}

func paintAgain() {
	if page := hosted.page; page != nil {
		_ = errors.Join(page.Hide(), page.Show())
		page.Resize()
	}
}

func windowProc(window, id, wParam, lParam uintptr) uintptr {
	switch id {
	case wmDestroy:
		hosted.window.Store(0)
		_, _, _ = postQuit.Call(0)
		return 0
	case wmFinish:
		_, _, _ = destroyWindow.Call(window)
		return 0
	case wmCommand:
		if isItem(controlItem, wParam, lParam) {
			hosted.frame.press()
		} else if isItem(signInItem, wParam, lParam) {
			hosted.frame.signIn()
		}
		return 0
	case wmOffer:
		if hosted.offered.Swap(false) {
			menu, _, _ := getMenu.Call(window)
			_ = addFrameItem(menu, signInItem, hosted.frame.signInLabel)
			_, _, _ = drawMenuBar.Call(window)
		}
		return 0
	case wmOpen:
		if address := hosted.next.Swap(nil); address != nil && hosted.page != nil {
			hosted.page.Navigate(*address)
		}
		return 0
	case wmRun:
		if script := hosted.script.Swap(nil); script != nil && hosted.view != nil {
			hosted.view.run(*script, nil)
		}
		return 0
	case wmRaise:
		how := uintptr(swShow)
		if minimized, _, _ := isIconic.Call(window); minimized != 0 {
			how = swRestore
		}
		if wasVisible, _, _ := showWindow.Call(window, how); wasVisible == 0 {
			paintAgain()
		}
		_, _, _ = setForeground.Call(window)
		return 0
	}
	if page := hosted.page; page != nil {
		switch id {
		case wmSize:
			page.Resize()
		case wmMove:
			_ = page.NotifyParentWindowPositionChanged()
		case wmSetFocus:
			page.Focus()
		}
	}
	result, _, _ := defWindowProc.Call(window, id, wParam, lParam)
	return result
}

func isItem(item, wParam, lParam uintptr) bool { return wParam == item && lParam == 0 }

func newFrameMenu(label string) (uintptr, error) {
	menu, _, err := createMenu.Call()
	if menu == 0 {
		return 0, err
	}
	return menu, addFrameItem(menu, controlItem, label)
}

func addFrameItem(menu, item uintptr, label string) error {
	text, err := windows.UTF16PtrFromString(label)
	if err != nil {
		return err
	}
	if added, _, err := appendMenu.Call(menu, 0, item, uintptr(unsafe.Pointer(text))); added == 0 {
		return err
	}
	return nil
}

func newHostWindow(title, control string) (uintptr, error) {
	menu, err := newFrameMenu(control)
	if err != nil {
		return 0, err
	}
	var module windows.Handle
	if err := windows.GetModuleHandleEx(windows.GET_MODULE_HANDLE_EX_FLAG_UNCHANGED_REFCOUNT, nil, &module); err != nil {
		return 0, err
	}
	arrow, _, _ := loadCursor.Call(0, 32512)
	icon, _, _ := loadIcon.Call(uintptr(module), appIcon)
	class := windowClass{proc: windows.NewCallback(windowProc), instance: module, icon: windows.Handle(icon), cursor: windows.Handle(arrow), background: 6, className: windows.StringToUTF16Ptr("TasktoWindow")}
	class.size = uint32(unsafe.Sizeof(class))
	if atom, _, err := registerClass.Call(uintptr(unsafe.Pointer(&class))); atom == 0 {
		return 0, err
	}
	name, err := windows.UTF16PtrFromString(title)
	if err != nil {
		return 0, err
	}
	window, _, err := createWindow.Call(0, uintptr(unsafe.Pointer(class.className)), uintptr(unsafe.Pointer(name)), windowStyle, useDefault, useDefault, 1280, 860, 0, menu, uintptr(module), 0)
	if window == 0 {
		return 0, err
	}
	return window, nil
}

func webviewFailed(hide func(), tell func(string), exit func(int)) func(error) {
	return func(err error) {
		hide()
		tell(windowFailure(fmt.Errorf("the WebView2 runtime did not start or stopped: %w", err)))
		exit(1)
	}
}

func hostWindow(policy windowPolicy, dir string, control frameControl) (failure error) {
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil && !errors.Is(err, comAlreadyStarted) {
		return err
	}
	hosted.frame = control
	window, err := newHostWindow(policy.title(), control.label)
	if err != nil {
		return err
	}
	_, _, _ = showWindow.Call(window, swShow)
	hide := func() { _, _, _ = showWindow.Call(window, swHide) }
	defer func() {
		if failure != nil {
			hide()
		}
	}()
	page := edge.NewChromium()
	page.SetErrorCallback(webviewFailed(hide, tellPerson, os.Exit))
	page.DataPath = dir
	page.NavigationCompletedCallback = func(*edge.ICoreWebView2, *edge.ICoreWebView2NavigationCompletedEventArgs) { control.loaded() }
	for _, kind := range []edge.CoreWebView2PermissionKind{edge.CoreWebView2PermissionKindUnknownPermission, edge.CoreWebView2PermissionKindCamera, edge.CoreWebView2PermissionKindGeolocation, edge.CoreWebView2PermissionKindOtherSensors} {
		page.SetPermission(kind, edge.CoreWebView2PermissionStateDeny)
	}
	if !page.Embed(window) || page.GetController() == nil {
		return errors.New("the WebView2 runtime did not start")
	}
	if err := confine(page, policy); err != nil {
		return err
	}
	hosted.page = page
	hosted.window.Store(window)
	post(wmOffer)
	page.Resize()
	page.Navigate(policy.server)
	page.Focus()
	for {
		var next message
		got, _, err := getMessage.Call(uintptr(unsafe.Pointer(&next)), 0, 0, 0)
		if got&messageFailed == messageFailed {
			return err
		}
		if got == 0 {
			return nil
		}
		_, _, _ = translateMessage.Call(uintptr(unsafe.Pointer(&next)))
		_, _, _ = dispatchMessage.Call(uintptr(unsafe.Pointer(&next)))
	}
}

func confine(page *edge.Chromium, policy windowPolicy) error {
	settings, err := page.GetSettings()
	if err != nil {
		return err
	}
	if err := errors.Join(settings.PutIsWebMessageEnabled(false), settings.PutAreHostObjectsAllowed(false), settings.PutAreDevToolsEnabled(false)); err != nil {
		return err
	}
	markWindow(settings)
	core, err := page.GetController().GetCoreWebView2()
	if err != nil {
		return err
	}
	view := (*comView)(unsafe.Pointer(core))
	hosted.view = view
	return errors.Join(
		view.on(viewNavigationStarting, view.orPair(policy, keepInside(policy))),
		view.on(viewFrameNavigationStarting, keepInside(policy)),
		view.on(viewNewWindowRequested, openHere(policy, page.Navigate)),
	)
}
