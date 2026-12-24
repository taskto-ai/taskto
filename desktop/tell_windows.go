package main

import (
	"fmt"
	"os"

	"golang.org/x/sys/windows"
)

func tellPerson(text string) {
	fmt.Fprintln(os.Stderr, text)
	message, err := windows.UTF16PtrFromString(text)
	if err != nil {
		return
	}
	_, _ = windows.MessageBox(0, message, windows.StringToUTF16Ptr("taskto"), windows.MB_OK|windows.MB_ICONWARNING|windows.MB_SETFOREGROUND)
}
