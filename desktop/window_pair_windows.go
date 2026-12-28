package main

import (
	"syscall"
	"unsafe"

	"github.com/wailsapp/go-webview2/pkg/edge"
	"golang.org/x/sys/windows"
)

const (
	viewSource           = 4
	viewExecuteScript    = 29
	navigationRedirected = 5
	settingsUserAgent    = 21
)

type comSettings struct {
	methods *[settingsUserAgent + 1]uintptr
}

func takeText(read func(text **uint16) uintptr) string {
	var text *uint16
	if failed(read(&text)) || text == nil {
		return ""
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(text))
	return windows.UTF16PtrToString(text)
}

func markWindow(settings *edge.ICoreWebViewSettings) {
	known := (*comSettings)(unsafe.Pointer(settings))
	agent := takeText(func(text **uint16) uintptr {
		result, _, _ := syscall.SyscallN(known.methods[settingsUserAgent], uintptr(unsafe.Pointer(known)), uintptr(unsafe.Pointer(text)))
		return result
	})
	if agent != "" {
		_ = settings.PutUserAgent(agent + " " + windowMark())
	}
}

func (v *comView) page() string {
	return takeText(func(text **uint16) uintptr {
		result, _, _ := syscall.SyscallN(v.methods[viewSource], uintptr(unsafe.Pointer(v)), uintptr(unsafe.Pointer(text)))
		return result
	})
}

func (a *comArgs) redirected() bool {
	var yes int32
	return !a.call(navigationRedirected, uintptr(unsafe.Pointer(&yes))) || yes != 0
}

func (v *comView) orPair(policy windowPolicy, keep func(*comArgs)) func(*comArgs) {
	next := ""
	answered := &comHandler{methods: &comHandlerMethods, handle: func(said *comArgs) {
		if said != nil && windows.UTF16PtrToString((*uint16)(unsafe.Pointer(said))) == "true" {
			policy.pressed(next, v.page(), hosted.frame.pair)
		}
		next = ""
	}}
	hosted.kept = append(hosted.kept, answered)
	return func(args *comArgs) {
		address, ok := args.address()
		byPerson := ok && args.asked(navigationAsked) && !args.redirected()
		keep(args)
		if script := policy.pressedScript(address, v.page()); byPerson && script != "" {
			next = address
			v.run(script, answered)
		}
	}
}

func (v *comView) run(script string, answered *comHandler) {
	if text, err := windows.UTF16PtrFromString(script); err == nil {
		_, _, _ = syscall.SyscallN(v.methods[viewExecuteScript], uintptr(unsafe.Pointer(v)), uintptr(unsafe.Pointer(text)), uintptr(unsafe.Pointer(answered)))
	}
}
