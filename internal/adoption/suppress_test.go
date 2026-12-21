package adoption

import "testing"

func TestTheMinimumIsNeverBelowTheFloor(t *testing.T) {
	for _, tc := range []struct {
		asked int64
		want  int64
	}{{-1, 5}, {0, 5}, {2, 5}, {3, 5}, {4, 5}, {5, 5}, {6, 6}, {50, 50}} {
		if got := EffectiveMin(tc.asked); got != tc.want {
			t.Errorf("EffectiveMin(%d) = %d, want %d", tc.asked, got, tc.want)
		}
	}
}

func TestAGroupIsShownOnlyAtTheMinimumOrMore(t *testing.T) {
	for _, tc := range []struct {
		members, limit int64
		want           bool
	}{{4, 5, false}, {5, 5, true}, {6, 5, true}, {0, 3, false}, {2, 3, false}, {3, 3, true}} {
		if got := GroupShown(tc.members, tc.limit); got != tc.want {
			t.Errorf("GroupShown(%d, %d) = %v, want %v", tc.members, tc.limit, got, tc.want)
		}
	}
}

func TestAFigureNeedsItsOwnCountAndItsComplementAtTheMinimum(t *testing.T) {
	for _, tc := range []struct {
		name              string
		own, whole, limit int64
		want              bool
	}{
		{"both at the minimum", 5, 10, 5, true},
		{"own one short", 4, 10, 5, false},
		{"complement one short", 6, 10, 5, false},
		{"everyone", 5, 5, 5, false},
		{"no one", 0, 8, 5, false},
		{"floor", 3, 6, 3, true},
		{"floor, complement one short", 4, 6, 3, false},
	} {
		if got := SplitShown(tc.own, tc.whole, tc.limit); got != tc.want {
			t.Errorf("%s: SplitShown(%d, %d, %d) = %v, want %v", tc.name, tc.own, tc.whole, tc.limit, got, tc.want)
		}
	}
}

func TestAGroupsAgentFiguresAlsoNeedThePeopleOutsideItAtTheMinimum(t *testing.T) {
	for _, tc := range []struct {
		name                                                  string
		agents, members, workspaceAgents, workspaceMembers, n int64
		want                                                  bool
	}{
		{"the group is the workspace", 5, 10, 5, 10, 5, true},
		{"outside has the minimum of each", 5, 10, 10, 20, 5, true},
		{"outside has one agent user short", 5, 10, 9, 20, 5, false},
		{"outside holds one non-agent person short", 5, 10, 11, 20, 5, false},
		{"outside agent users all of them", 5, 10, 15, 20, 5, false},
		{"outside is below the minimum", 5, 10, 5, 12, 5, false},
		{"own split fails", 4, 10, 10, 20, 5, false},
	} {
		if got := GroupAgentsShown(tc.agents, tc.members, tc.workspaceAgents, tc.workspaceMembers, tc.n); got != tc.want {
			t.Errorf("%s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestATokenFigureIsUnreportedNotZeroWhenNoEngineReportedIt(t *testing.T) {
	if f := gatedTokens(true, nil); f.Status != StatusUnreported || f.Value != nil {
		t.Fatalf("unreported tokens = %+v", f)
	}
	zero := int64(0)
	if f := gatedTokens(true, &zero); f.Status != StatusShown || f.Value == nil || *f.Value != 0 {
		t.Fatalf("a reported zero = %+v", f)
	}
	if f := gatedTokens(false, &zero); f.Status != StatusSuppressed || f.Value != nil {
		t.Fatalf("suppressed tokens = %+v", f)
	}
}
