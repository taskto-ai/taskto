package adoption

import (
	"fmt"
	"math/rand"
	"testing"
)

func TestAPairOfGroupsThatLeavesOnePersonOutsideHidesTheLargerOnesMemberCount(t *testing.T) {
	w := newWorld(t)
	all := w.people(30)
	w.group("Fourteen", ids(0, 14, all))
	w.group("Fifteen", ids(14, 29, all))
	r := w.usage(5)
	if value(t, r.Workspace.Members) != 30 {
		t.Fatalf("workspace = %+v", r.Workspace)
	}
	if value(t, r.Groups[0].Figures.Members) != 14 {
		t.Fatalf("the smaller group = %+v", r.Groups[0].Figures)
	}
	if r.Groups[1].Status != StatusShown || r.Groups[1].Name == nil {
		t.Fatalf("the larger group is still listed by name: %+v", r.Groups[1])
	}
	wantSuppressed(t, "the larger group's member count", r.Groups[1].Figures.Members)
}

func TestAPairOfGroupsThatLeavesFiveOutsideKeepsBothCounts(t *testing.T) {
	w := newWorld(t)
	all := w.people(30)
	w.group("Thirteen", ids(0, 13, all))
	w.group("Twelve", ids(13, 25, all))
	r := w.usage(5)
	if value(t, r.Groups[0].Figures.Members) != 13 || value(t, r.Groups[1].Figures.Members) != 12 {
		t.Fatalf("groups = %+v %+v", r.Groups[0].Figures, r.Groups[1].Figures)
	}
}

func TestAStraddlingGroupKeepsOnlyWhatNoSumOfShownFiguresCanIsolate(t *testing.T) {
	w := newWorld(t)
	all := w.people(30)
	w.group("Fourteen", ids(0, 14, all))
	w.group("Fifteen", ids(14, 29, all))
	w.group("Straddle", ids(10, 18, all))
	r := w.usage(5)
	wantSuppressed(t, "the first group", r.Groups[0].Figures.Members)
	wantSuppressed(t, "the second group", r.Groups[1].Figures.Members)
	if value(t, r.Groups[2].Figures.Members) != 8 {
		t.Fatalf("straddle = %+v", r.Groups[2].Figures)
	}
}

func TestOverlappingGroupsThatLeaveOnePersonOutsideHideTheLargerOne(t *testing.T) {
	w := newWorld(t)
	all := w.people(30)
	w.group("Low", ids(0, 16, all))
	w.group("High", ids(10, 29, all))
	r := w.usage(5)
	if value(t, r.Groups[0].Figures.Members) != 16 {
		t.Fatalf("low = %+v", r.Groups[0].Figures)
	}
	wantSuppressed(t, "the larger group", r.Groups[1].Figures.Members)
}

func TestAPairOfGroupsThatLeavesOneNonAgentOutsideHidesTheLargerOnesAgentFigures(t *testing.T) {
	w := newWorld(t)
	all := w.people(30)
	w.turns(w.ws, ids(0, 7, all), day, "cli", 2, 3, 4)
	w.turns(w.ws, ids(14, 22, all), day, "cli", 2, 3, 4)
	w.group("Fourteen", ids(0, 14, all))
	w.group("Fifteen", ids(14, 29, all))
	r := w.usage(5)
	if value(t, r.Workspace.AgentUsers) != 15 {
		t.Fatalf("workspace = %+v", r.Workspace)
	}
	if value(t, r.Groups[0].Figures.AgentUsers) != 7 {
		t.Fatalf("the smaller group = %+v", r.Groups[0].Figures)
	}
	big := r.Groups[1].Figures
	wantSuppressed(t, "agent users", big.AgentUsers)
	wantSuppressed(t, "turns", big.Turns)
	wantSuppressed(t, "input tokens", big.InputTokens)
	wantSuppressed(t, "output tokens", big.OutputTokens)
}

func TestAParentWithDisjointChildrenDoesNotLeaveOnePersonToSubtraction(t *testing.T) {
	w := newWorld(t)
	all := w.people(30)
	w.group("Parent", ids(0, 17, all))
	w.group("First child", ids(0, 8, all))
	w.group("Second child", ids(8, 16, all))
	r := w.usage(5)
	wantSuppressed(t, "the parent's member count", r.Groups[0].Figures.Members)
	if r.Groups[0].Status != StatusShown || r.Groups[0].Name == nil {
		t.Fatalf("the parent is still listed by name: %+v", r.Groups[0])
	}
	if value(t, r.Groups[1].Figures.Members) != 8 || value(t, r.Groups[2].Figures.Members) != 8 {
		t.Fatalf("children = %+v %+v", r.Groups[1].Figures, r.Groups[2].Figures)
	}
}

func TestAnIntersectionGroupDoesNotLeaveTwoPeopleToSubtraction(t *testing.T) {
	w := newWorld(t)
	all := w.people(26)
	w.group("East", ids(0, 16, all))
	w.group("Middle", ids(8, 24, all))
	w.group("Both", ids(8, 16, all))
	r := w.usage(5)
	wantSuppressed(t, "the first group's member count", r.Groups[0].Figures.Members)
	if value(t, r.Groups[1].Figures.Members) != 16 || value(t, r.Groups[2].Figures.Members) != 8 {
		t.Fatalf("groups = %+v %+v", r.Groups[1].Figures, r.Groups[2].Figures)
	}
}

func TestAParentWithDisjointChildrenDoesNotLeaveOneAgentUserToSubtraction(t *testing.T) {
	w := newWorld(t)
	all := w.people(50)
	w.turns(w.ws, ids(0, 6, all), day, "cli", 2, 3, 4)
	w.turns(w.ws, ids(12, 18, all), day, "cli", 2, 3, 4)
	w.turns(w.ws, ids(24, 25, all), day, "cli", 2, 3, 4)
	w.turns(w.ws, ids(30, 38, all), day, "cli", 2, 3, 4)
	w.group("Parent", ids(0, 25, all))
	w.group("First child", ids(0, 12, all))
	w.group("Second child", ids(12, 24, all))
	r := w.usage(5)
	wantSuppressed(t, "the parent's agent users", r.Groups[0].Figures.AgentUsers)
	if value(t, r.Groups[1].Figures.AgentUsers) != 6 || value(t, r.Groups[2].Figures.AgentUsers) != 6 {
		t.Fatalf("children = %+v %+v", r.Groups[1].Figures, r.Groups[2].Figures)
	}
}

func TestASeededReportLeavesNoFewPeopleToAnySumOfShownFigures(t *testing.T) {
	rng := rand.New(rand.NewSource(1681))
	leaked := 0
	for run := 0; run < 40; run++ {
		w := newWorld(t)
		n := 12 + rng.Intn(36)
		all := w.people(n)
		limit := int64(5 + rng.Intn(3))
		agents := map[int64]bool{}
		for _, id := range all {
			if rng.Intn(2) == 0 {
				agents[id] = true
				w.turns(w.ws, []int64{id}, day, "cli", 1, 1, 1)
			}
		}
		sets, _ := randomFamily(rng, int64(n), 2+rng.Intn(4))
		for g, members := range sets {
			ofAll := make([]int64, len(members))
			for i, m := range members {
				ofAll[i] = all[m]
			}
			sets[g] = ofAll
			w.group(fmt.Sprintf("Seeded Group %d", g), ofAll)
		}
		r := w.usage(limit)
		if r.Suppressed {
			continue
		}
		membersShown := make([]bool, len(sets))
		agentsShown := make([]bool, len(sets))
		for i, g := range r.Groups {
			if g.Status != StatusShown {
				continue
			}
			membersShown[i] = g.Figures.Members.Status == StatusShown
			agentsShown[i] = g.Figures.AgentUsers.Status == StatusShown
		}
		if combo, bad := leakingCombination(all, sets, membersShown, nil, limit); bad {
			t.Fatalf("run %d, N=%d: shown member counts %v, the combination %v isolates a few people", run, limit, membersShown, combo)
		}
		if r.Workspace.AgentUsers.Status == StatusShown {
			if combo, bad := leakingCombination(all, sets, agentsShown, agents, limit); bad {
				t.Fatalf("run %d, N=%d: shown agent figures %v, the combination %v isolates a few people", run, limit, agentsShown, combo)
			}
		}
		leaked++
	}
	if leaked == 0 {
		t.Fatal("every seeded report was suppressed whole, so nothing was checked")
	}
}
