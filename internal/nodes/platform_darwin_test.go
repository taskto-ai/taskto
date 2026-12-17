package nodes

import (
	"errors"
	"testing"
)

func TestTheGateStateEntryStubAnswersItsFixedError(t *testing.T) {
	err := checkGateStateEntryWith("/", supervisorMetadata{}, 0, 0, nil)
	if !errors.Is(err, errGateStateEntryLinuxOnly) {
		t.Errorf("checkGateStateEntry: %v", err)
	}
}
