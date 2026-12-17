package nodes

import (
	"errors"
	"testing"
)

func TestEveryMacOSStubAnswersTheSameFixedError(t *testing.T) {
	err := checkGateStateEntryWith("/", supervisorMetadata{}, 0, 0, nil)
	if !errors.Is(err, ErrMacOSUnsupported) {
		t.Errorf("checkGateStateEntry: %v", err)
	}
}
