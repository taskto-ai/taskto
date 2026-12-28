//go:build !windows && !(darwin && cgo) && !(linux && gtk3)

package main

import "errors"

func raiseWindow() {}

func closeWindow() {}

func openInWindow(string) {}

func offerSignIn() {}

func runInWindow(string) {}

func hostWindow(windowPolicy, string, frameControl) error {
	return errors.New("this build can't keep the taskto window on its server, so it doesn't open one")
}
