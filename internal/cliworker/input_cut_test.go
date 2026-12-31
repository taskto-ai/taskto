package cliworker

import (
	"strings"
	"testing"
)

func TestAQuestionWhoseInputWasCutIsKnown(t *testing.T) {
	for input, want := range map[string]bool{
		cut(strings.Repeat("a", maxPermissionInput+1), maxPermissionInput): true,
		cut(strings.Repeat("é", maxPermissionInput), maxPermissionInput):   true,
		strings.Repeat("a", maxPermissionInput):                            false,
		"short…":                                                           false,
	} {
		if InputWasCut(input) != want {
			t.Errorf("%d bytes ending in %q: %v", len(input), input[len(input)-4:], !want)
		}
	}
}
