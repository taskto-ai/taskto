//go:build (linux && gtk3) || (darwin && cgo)

package main

import "C"

//export tasktoWindowMark
func tasktoWindowMark() *C.char { return C.CString(windowMark()) }

//export tasktoPressedScript
func tasktoPressedScript(address, page *C.char) *C.char {
	return C.CString(shown.pressedScript(C.GoString(address), C.GoString(page)))
}

//export tasktoPair
func tasktoPair(address, page *C.char) {
	shown.pressed(C.GoString(address), C.GoString(page), frame.pass)
}
