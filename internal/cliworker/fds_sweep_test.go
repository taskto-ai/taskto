//go:build unix

package cliworker

import (
	"errors"
	"testing"
)

func TestTheFallbackSweepRefusesALimitItWouldNotCover(t *testing.T) {
	if err := sweepUpTo(fdSweepLimit + 1); !errors.Is(err, errDescriptorSweep) {
		t.Fatalf("sweepUpTo over the cap = %v, want errDescriptorSweep", err)
	}
	if err := sweepUpTo(64); err != nil {
		t.Fatalf("sweepUpTo(64) = %v", err)
	}
}
