package main

import (
	"errors"
	"testing"
)

func TestTheProtectedCommandsRefuseOnAMacAndSayWhatToRunInstead(t *testing.T) {
	for _, args := range [][]string{{"run"}, {"supervise"}, {"install"}, {"uninstall"}, {"doctor"}, {"gate"}, {"unknown"}} {
		if err := runProtectedNode(args); !errors.Is(err, errProtectedNode) {
			t.Errorf("%q: %v", args, err)
		}
	}
	for _, args := range [][]string{{"run"}, {"supervise"}, {"gate"}, {"unknown"}} {
		if err := runNodeGate(args); !errors.Is(err, errProtectedNode) {
			t.Errorf("%q: %v", args, err)
		}
	}
}
