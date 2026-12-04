//go:build darwin

package browser

import (
	"testing"

	"golang.org/x/sys/unix"
)

func TestTheBootIDIsTheBootSessionAndNotTheClock(t *testing.T) {
	want, err := unix.Sysctl("kern.bootsessionuuid")
	if err != nil || want == "" {
		t.Fatalf("kern.bootsessionuuid: %q, %v", want, err)
	}
	got, err := bootID()
	if err != nil || got != want {
		t.Fatalf("bootID %q, want %q: %v", got, want, err)
	}
}
