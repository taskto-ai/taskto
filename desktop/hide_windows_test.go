package main

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

const startedAsChild = "started"

func init() {
	if os.Getenv(fakeMode) != startedAsChild {
		return
	}
	console, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetConsoleWindow").Call()
	var given windows.StartupInfo
	if err := windows.GetStartupInfo(&given); err != nil {
		os.Exit(1)
	}
	fmt.Printf("console=%t hidden=%t\n", console != 0, given.Flags&windows.STARTF_USESHOWWINDOW != 0 && given.ShowWindow == windows.SW_HIDE)
	os.Exit(0)
}

func TestAChildHasNoConsoleAndItsWindowIsNotHidden(t *testing.T) {
	t.Setenv(fakeMode, startedAsChild)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var said strings.Builder
	started, err := startChild(&said, &said, self)
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-started.done:
	case <-time.After(30 * time.Second):
		started.end(0)
		t.Fatal("the child did not end")
	}
	if got := strings.TrimSpace(said.String()); got != "console=false hidden=false" {
		t.Fatalf("%q", got)
	}
}
