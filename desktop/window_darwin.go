//go:build darwin && cgo

package main

/*
#cgo CFLAGS: -x objective-c -fobjc-arc -mmacosx-version-min=12.0
#cgo LDFLAGS: -framework Cocoa -framework WebKit -mmacosx-version-min=12.0
#include <stdlib.h>
void tasktoHost(const char *server, const char *title, const char *control);
void tasktoPost(int raise);
void tasktoOpen(const char *address);
void tasktoOffer(const char *label);
void tasktoRun(const char *script);
*/
import "C"

import "unsafe"

var (
	shown windowPolicy
	frame frameControl
)

//export tasktoControl
func tasktoControl() { frame.press() }

//export tasktoSignIn
func tasktoSignIn() { frame.signIn() }

//export tasktoLoaded
func tasktoLoaded() { frame.loaded() }

//export tasktoStays
func tasktoStays(uri *C.char) C.int { return cBool(shown.stays(C.GoString(uri))) }

//export tasktoReplacesPage
func tasktoReplacesPage(uri *C.char) C.int { return cBool(shown.replacesPage(C.GoString(uri))) }

//export tasktoOutside
func tasktoOutside(uri *C.char) C.int { return cBool(opensOutside(C.GoString(uri))) }

func cBool(yes bool) C.int {
	if yes {
		return 1
	}
	return 0
}

func raiseWindow() { C.tasktoPost(1) }

func closeWindow() { C.tasktoPost(0) }

func openInWindow(address string) {
	text := C.CString(address)
	defer C.free(unsafe.Pointer(text))
	C.tasktoOpen(text)
}

func offerSignIn() {
	text := C.CString(systemWords().say("sign_in"))
	defer C.free(unsafe.Pointer(text))
	C.tasktoOffer(text)
}

func runInWindow(script string) {
	text := C.CString(script)
	defer C.free(unsafe.Pointer(text))
	C.tasktoRun(text)
}

func hostWindow(policy windowPolicy, _ string, control frameControl) error {
	shown, frame = policy, control
	server, title, label := C.CString(policy.server), C.CString(policy.title()), C.CString(control.label)
	defer C.free(unsafe.Pointer(server))
	defer C.free(unsafe.Pointer(title))
	defer C.free(unsafe.Pointer(label))
	C.tasktoHost(server, title, label)
	return nil
}
