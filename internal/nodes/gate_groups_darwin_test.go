package nodes

import "testing"

func TestTheGateStateAcceptsTheGatesOwnGroupAsItsOnlyGroupOnMacOS(t *testing.T) {
	for name, tc := range map[string]struct {
		groups []int
		want   bool
	}{
		"none":        {nil, true},
		"its own":     {[]int{401}, true},
		"another":     {[]int{20}, false},
		"its own and": {[]int{401, 20}, false},
	} {
		if got := gateGroupsOnly(tc.groups, 401); got != tc.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}
