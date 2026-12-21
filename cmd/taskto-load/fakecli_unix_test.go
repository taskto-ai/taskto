//go:build unix

package main

import (
	"testing"

	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/loadtest"
)

func TestTheHarnessReadsWhatTheFakeCLIWritesItsGaugeAs(t *testing.T) {
	if loadtest.GaugePeakPrefix != clitest.GaugePeakPrefix {
		t.Fatalf("the harness reads %q files, the fake writes %q", loadtest.GaugePeakPrefix, clitest.GaugePeakPrefix)
	}
}
