package nodeactivity

import "testing"

func TestAPauseIsTheReasonShownAndNeverHidesAnUnsafeAccount(t *testing.T) {
	is := func(v bool) func() bool { return func() bool { return v } }
	for _, tc := range []struct {
		paused, unsafe bool
		want           Hold
	}{{false, false, Free}, {true, false, Paused}, {false, true, UnsafeAccount}, {true, true, Paused}} {
		holding := NewHolding(is(tc.paused), is(tc.unsafe))
		if got := holding.Now(); got != tc.want || holding.AccountUnsafe() != tc.unsafe {
			t.Errorf("paused %v, unsafe %v: %q, unsafe account %v", tc.paused, tc.unsafe, got, holding.AccountUnsafe())
		}
	}
	if (Holding{}).Now() != Free || (Holding{}).AccountUnsafe() {
		t.Error("a node with no switch is held")
	}
}
