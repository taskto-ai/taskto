package main

import (
	"os"

	"golang.org/x/sys/windows"
)

func takeOutput() (*os.File, error) {
	kept := os.Stdout
	os.Stdout = os.Stderr
	if err := windows.SetStdHandle(windows.STD_OUTPUT_HANDLE, windows.Handle(os.Stderr.Fd())); err != nil {
		return nil, err
	}
	if handle := windows.Handle(kept.Fd()); handle != 0 && handle != windows.InvalidHandle {
		return kept, windows.SetHandleInformation(handle, windows.HANDLE_FLAG_INHERIT, 0)
	}
	return kept, nil
}
