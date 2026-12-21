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

func TestAnOverlappingGroupDoesNotLiftTheGuardOnTwoThatLeaveOneOutside(t *testing.T) {
	w := newWorld(t)
	all := w.people(30)
	w.group("Fourteen", ids(0, 14, all))
	w.group("Fifteen", ids(14, 29, all))
	w.group("Straddle", ids(10, 18, all))
	r := w.usage(5)
	wantSuppressed(t, "the larger of the pair", r.Groups[1].Figures.Members)
	if value(t, r.Groups[0].Figures.Members) != 14 || value(t, r.Groups[2].Figures.Members) != 8 {
		t.Fatalf("groups = %+v %+v", r.Groups[0].Figures, r.Groups[2].Figures)
	}
}

func TestOverlappingGroupsThatCannotBeAddedTogetherAreBothKept(t *testing.T) {
	w := newWorld(t)
	all := w.people(30)
	w.group("Low", ids(0, 16, all))
	w.group("High", ids(10, 29, all))
	r := w.usage(5)
	if value(t, r.Groups[0].Figures.Members) != 16 || value(t, r.Groups[1].Figures.Members) != 19 {
		t.Fatalf("groups = %+v %+v", r.Groups[0].Figures, r.Groups[1].Figures)
	}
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

func TestASeededReportLeavesNoFewPeopleToASubtractionOfShownGroups(t *testing.T) {
	rng := rand.New(rand.NewSource(1681))
	for run := 0; run < 40; run++ {
		w := newWorld(t)
		n := 8 + rng.Intn(24)
		all := w.people(n)
		limit := int64(3 + rng.Intn(3))
		agents := map[int64]bool{}
		for _, id := range all {
			if rng.Intn(2) == 0 {
				agents[id] = true
				w.turns(w.ws, []int64{id}, day, "cli", 1, 1, 1)
			}
		}
		var sets [][]int64
		for g := 0; g < 2+rng.Intn(4); g++ {
			var members []int64
			if rng.Intn(3) == 0 {
				for _, id := range all {
					if rng.Intn(3) == 0 {
						members = append(members, id)
					}
				}
			} else {
				start := rng.Intn(n)
				end := start + 1 + rng.Intn(n-start)
				members = append(members, all[start:end]...)
			}
			w.group(fmt.Sprintf("Seeded Group %d", g), members)
			sets = append(sets, members)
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
		if rest, kept, bad := isolatedBySubtraction(all, sets, membersShown, nil, limit); bad {
			t.Fatalf("run %d, N=%d: shown member counts %v leave %d people (%d)", run, limit, membersShown, rest, kept)
		}
		if r.Workspace.AgentUsers.Status == StatusShown {
			if rest, kept, bad := isolatedBySubtraction(all, sets, agentsShown, agents, limit); bad {
				t.Fatalf("run %d, N=%d: shown agent figures %v leave %d people with %d agent users", run, limit, agentsShown, rest, kept)
			}
		}
	}
}
