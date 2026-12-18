package nodes

import "testing"

func TestTheGateStateAcceptsNoGroupsOnLinux(t *testing.T) {
	if !gateGroupsOnly(nil, 401) || gateGroupsOnly([]int{401}, 401) {
		t.Fatal("the gate may have no supplementary group on Linux")
	}
}
