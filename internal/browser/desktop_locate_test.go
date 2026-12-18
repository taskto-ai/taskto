package browser

import (
	"sync/atomic"
	"testing"
)

func TestADesktopHostLooksForChromeOnlyWhenAskedAndOnlyOnce(t *testing.T) {
	var calls atomic.Int32
	host := &DesktopHost{Locate: func() string {
		calls.Add(1)
		return "/found/chrome"
	}}
	if calls.Load() != 0 {
		t.Fatal("Chrome was looked for before anything asked for it")
	}
	for range 3 {
		if got := host.Bin(Chromium); got != "/found/chrome" {
			t.Fatalf("Bin = %q", got)
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("Chrome was looked for %d times", calls.Load())
	}
}

func TestADesktopHostWithAChromePathDoesNotLookForOne(t *testing.T) {
	host := &DesktopHost{Chrome: "/given/chrome", Locate: func() string {
		t.Fatal("looked for Chrome although a path was given")
		return ""
	}}
	if got := host.Bin(Chromium); got != "/given/chrome" {
		t.Fatalf("Bin = %q", got)
	}
}
