//go:build linux

package main

import (
	"errors"
	"testing"
)

func TestDispatchNodeInstaller(t *testing.T) {
	calls := 0
	failure := errors.New("provision failed")
	provision := func(name string) error {
		calls++
		if name != "person" {
			t.Fatalf("login = %q", name)
		}
		return failure
	}
	for _, args := range [][]string{nil, {""}, {"--help"}, {"-person"}, {"person", "other"}} {
		if err := dispatchNodeInstaller(args, provision); err == nil || calls != 0 {
			t.Fatalf("args %q: err=%v calls=%d", args, err, calls)
		}
	}
	if err := dispatchNodeInstaller([]string{"person"}, provision); !errors.Is(err, failure) || calls != 1 {
		t.Fatalf("err=%v calls=%d", err, calls)
	}
}
