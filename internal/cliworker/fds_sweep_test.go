//go:build unix

package cliworker

import (
	"errors"
	"testing"
)

func TestTheHelperRefusesToStartWhenItCannotListItsDescriptors(t *testing.T) {
	missing := t.TempDir() + "/none"
	if err := closeListedOnExec([]string{missing}); !errors.Is(err, errDescriptorSweep) {
		t.Fatalf("closeListedOnExec without a listing = %v, want errDescriptorSweep", err)
	}
	if err := closeListedOnExec([]string{missing, "/dev/fd"}); err != nil {
		t.Fatalf("closeListedOnExec with /dev/fd = %v", err)
	}
}
