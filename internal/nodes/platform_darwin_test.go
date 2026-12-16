package nodes

import (
	"context"
	"errors"
	"testing"
)

func TestEveryMacOSStubAnswersTheSameFixedError(t *testing.T) {
	_, prepareErr := prepareNodeChild(context.Background(), 1, 1, nil)
	_, displayErr := DiscoverDisplay()
	_, accountsErr := verifyInstalledAccounts()
	_, homeErr := openGateHome("/", 1)
	lifecycleErr := verifiedLifecycle(nil, 1, 1, 1, 1, "/", nil)(context.Background())
	for name, err := range map[string]error{
		"bootstrapGate":         bootstrapGate(supervisorMetadata{}, 1),
		"checkGateStateEntry":   checkGateStateEntryWith("/", supervisorMetadata{}, 0, 0, nil),
		"prepareNodeChild":      prepareErr,
		"DiscoverDisplay":       displayErr,
		"ProtectNodeForHandoff": ProtectNodeForHandoff(),
		"verifyInstalled":       accountsErr,
		"verifiedLifecycle":     lifecycleErr,
		"openGateHome":          homeErr,
	} {
		if !errors.Is(err, ErrMacOSUnsupported) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
