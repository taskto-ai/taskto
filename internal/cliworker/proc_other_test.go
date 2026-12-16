//go:build !unix

package cliworker

import (
	"errors"
	"io"
	"testing"
)

func TestUnsupportedWorkerRefusesFilesAndOwnershipChecks(t *testing.T) {
	if w, err := New(Config{Node: &NodeMode{}}); w != nil || !errors.Is(err, errUnsupported) {
		t.Fatalf("worker = %v, err = %v", w, err)
	}
	if err := new(Worker).checkLegacyOwners(0); !errors.Is(err, errUnsupported) {
		t.Fatalf("owner check = %v", err)
	}
	for _, op := range []string{"filesput", "filescollect", "filesremove"} {
		if err := runFilesOp(helperRequest{Op: op}, Layout{}, nil, io.Discard); !errors.Is(err, errUnsupported) {
			t.Fatalf("%s = %v", op, err)
		}
	}
}
