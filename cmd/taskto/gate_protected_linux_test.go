package main

import "testing"

func TestTheProtectedNodeOnLinuxHasNoRootUpdate(t *testing.T) {
	if rootUpdatesTheProtectedNode {
		t.Fatal("root may update the protected node on Linux")
	}
	for _, args := range [][]string{nil, {"update"}, {"install"}} {
		if handled, err := updateProtected(args); handled || err != nil {
			t.Errorf("%v: handled=%v err=%v", args, handled, err)
		}
	}
}
