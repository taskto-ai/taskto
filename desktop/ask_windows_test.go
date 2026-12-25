package main

import (
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestEnterKeepsTheWorkAndOnlyYesEndsIt(t *testing.T) {
	const keyDown, command, enter = 0x0100, 0x0111, 0x0D
	user32 := windows.NewLazySystemDLL("user32.dll")
	find, post := user32.NewProc("FindWindowW"), user32.NewProc("PostMessageW")
	caption, err := syscall.UTF16FromString("taskto")
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		message, key uintptr
		want         bool
	}{{keyDown, enter, false}, {command, answerYes, true}} {
		answered := make(chan bool, 1)
		go func() { answered <- askPerson("Quit taskto?", "1 activity is running.", "", "") }()
		var box uintptr
		eventually(t, "the question opened", func() bool {
			box, _, _ = find.Call(0, uintptr(unsafe.Pointer(&caption[0])))
			return box != 0
		})
		time.Sleep(200 * time.Millisecond)
		_, _, _ = post.Call(box, c.message, c.key, 0)
		select {
		case agreed := <-answered:
			if agreed != c.want {
				t.Errorf("message %#x %d answered %v", c.message, c.key, agreed)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the question was not answered")
		}
		eventually(t, "the question closed", func() bool { open, _, _ := user32.NewProc("IsWindow").Call(box); return open == 0 })
	}
}
