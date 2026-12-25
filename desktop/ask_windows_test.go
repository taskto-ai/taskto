package main

import (
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestEnterKeepsTheWorkAndOnlyYesEndsIt(t *testing.T) {
	const keyDown, command, enter, classSize = 0x0100, 0x0111, 0x0D, 16
	post := windows.NewLazySystemDLL("user32.dll").NewProc("PostMessageW")
	var box windows.HWND
	look := syscall.NewCallback(func(window windows.HWND, _ uintptr) uintptr {
		var process uint32
		_, _ = windows.GetWindowThreadProcessId(window, &process)
		class := make([]uint16, classSize)
		_, _ = windows.GetClassName(window, &class[0], classSize)
		if process == windows.GetCurrentProcessId() && windows.UTF16ToString(class) == "#32770" && windows.IsWindowVisible(window) {
			box = window
		}
		return 1
	})
	for _, c := range []struct {
		message, key uintptr
		want         bool
	}{{keyDown, enter, false}, {command, answerYes, true}} {
		answered := make(chan bool, 1)
		go func() { answered <- askPerson("Quit taskto?", "1 activity is running.", "", "") }()
		box = 0
		eventually(t, "the question opened", func() bool {
			_ = windows.EnumWindows(look, nil)
			return box != 0
		})
		time.Sleep(200 * time.Millisecond)
		_, _, _ = post.Call(uintptr(box), c.message, c.key, 0)
		select {
		case agreed := <-answered:
			if agreed != c.want {
				t.Errorf("message %#x %d answered %v", c.message, c.key, agreed)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the question was not answered")
		}
		eventually(t, "the question closed", func() bool { return !windows.IsWindow(box) })
	}
}
