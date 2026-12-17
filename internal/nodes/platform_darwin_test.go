package nodes

import (
	"context"
	"errors"
	"testing"
)

func TestEveryMacOSStubAnswersTheSameFixedError(t *testing.T) {
	_, prepareErr := prepareNodeChild(context.Background(), 1, 1, nil)
	_, accountsErr := verifyInstalledAccounts()
	lifecycleErr := verifiedLifecycle(nil, 1, 1, 1, 1, "/", nil)(context.Background())
	for name, err := range map[string]error{
		"checkGateStateEntry": checkGateStateEntryWith("/", supervisorMetadata{}, 0, 0, nil),
		"prepareNodeChild":    prepareErr,
		"verifyInstalled":     accountsErr,
		"verifiedLifecycle":   lifecycleErr,
	} {
		if !errors.Is(err, ErrMacOSUnsupported) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
