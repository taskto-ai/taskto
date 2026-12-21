package adoption

import (
	"fmt"
	"math/rand"
	"testing"
)

type madeKind struct {
	name string
	seed func(w *world, s shelf, users []int64, agent int, n int)
	of   func(*MadeFigures) Made
}

var madeKinds = []madeKind{
	{"apps", (*world).apps, func(f *MadeFigures) Made { return f.Apps }},
	{"cards", (*world).cards, func(f *MadeFigures) Made { return f.Cards }},
}

func (k madeKind) both(w *world, s shelf, users []int64, person, agent int) {
	k.seed(w, s, users, 0, person)
	k.seed(w, s, users, 1, agent)
}

func madeFamilies(m Made) [3]Figure {
	return [3]Figure{m.Total, m.ByAgent, m.ByPerson}
}

var madeFamilyNames = [3]string{"total", "by agent", "by person"}

func TestAParentWithDisjointChildrenDoesNotLeaveOneMakerToSubtractionInCreated(t *testing.T) {
	for _, k := range madeKinds {
		t.Run(k.name, func(t *testing.T) {
			w := newWorld(t)
			all := w.people(50)
			s := w.shelf(w.ws, all[0])
			w.group("Parent", ids(0, 25, all))
			w.group("First child", ids(0, 12, all))
			w.group("Second child", ids(12, 24, all))
			k.both(w, s, ids(0, 6, all), 2, 1)
			k.both(w, s, ids(12, 18, all), 2, 1)
			k.both(w, s, ids(24, 25, all), 7, 5)
			k.both(w, s, ids(30, 36, all), 2, 1)
			r := w.made(5)
			if r.Suppressed || r.Workspace == nil || len(r.Groups) != 3 {
				t.Fatalf("report = %+v", r)
			}
			for i, f := range madeFamilies(k.of(r.Workspace)) {
				if value(t, f) == 0 {
					t.Fatalf("workspace %s = %+v", madeFamilyNames[i], f)
				}
			}
			if r.Groups[0].Status != StatusShown || r.Groups[0].Name == nil {
				t.Fatalf("the parent is still listed by name: %+v", r.Groups[0])
			}
			for i, f := range madeFamilies(k.of(r.Groups[0].Figures)) {
				wantSuppressed(t, "the parent's "+madeFamilyNames[i], f)
			}
			for c := 1; c <= 2; c++ {
				got := madeFamilies(k.of(r.Groups[c].Figures))
				want := [3]int64{18, 6, 12}
				for i := range got {
					if value(t, got[i]) != want[i] {
						t.Fatalf("child %d %s = %+v, want %d", c, madeFamilyNames[i], got[i], want[i])
					}
				}
			}
		})
	}
}

func TestAnIntersectionGroupDoesNotLeaveTwoMakersToSubtractionInCreated(t *testing.T) {
	for _, k := range madeKinds {
		t.Run(k.name, func(t *testing.T) {
			w := newWorld(t)
			all := w.people(32)
			s := w.shelf(w.ws, all[0])
			w.group("East", ids(0, 20, all))
			w.group("Middle", ids(10, 30, all))
			w.group("Both", ids(10, 20, all))
			k.both(w, s, ids(0, 5, all), 2, 1)
			k.both(w, s, ids(10, 15, all), 2, 1)
			k.both(w, s, ids(20, 25, all), 2, 1)
			k.both(w, s, ids(30, 32, all), 5, 2)
			r := w.made(5)
			if r.Suppressed || r.Workspace == nil || len(r.Groups) != 3 {
				t.Fatalf("report = %+v", r)
			}
			if r.Groups[0].Status != StatusShown || r.Groups[0].Name == nil {
				t.Fatalf("the first group is still listed by name: %+v", r.Groups[0])
			}
			for i, f := range madeFamilies(k.of(r.Groups[0].Figures)) {
				wantSuppressed(t, "the first group's "+madeFamilyNames[i], f)
			}
			for g, want := range map[int][3]int64{1: {30, 10, 20}, 2: {15, 5, 10}} {
				got := madeFamilies(k.of(r.Groups[g].Figures))
				for i := range got {
					if value(t, got[i]) != want[i] {
						t.Fatalf("group %d %s = %+v, want %d", g, madeFamilyNames[i], got[i], want[i])
					}
				}
			}
		})
	}
}

func nestedFamily(rng *rand.Rand, n int) [][]int64 {
	parent := n/2 + rng.Intn(n/6)
	right := parent - 1 - rng.Intn(2)
	left := right / 2
	sets := [][]int64{seq(0, int64(parent)), seq(0, int64(left)), seq(int64(left), int64(right))}
	if rng.Intn(2) == 0 {
		low := rng.Intn(n / 2)
		sets = append(sets, seq(int64(low), int64(low+n/3)), seq(int64(low), int64(low+n/6)))
	}
	return sets
}

func TestASeededCreatedReportLeavesNoFewMakersToAnySumOfShownFigures(t *testing.T) {
	rng := rand.New(rand.NewSource(1682))
	checked := 0
	for run := 0; run < 60; run++ {
		w := newWorld(t)
		n := 50 + rng.Intn(31)
		all := w.people(n)
		s := w.shelf(w.ws, all[0])
		limit := int64(5 + rng.Intn(2))
		makers := [3]map[int64]bool{{}, {}, {}}
		kind := madeKinds[rng.Intn(len(madeKinds))]
		density := 2 + rng.Intn(2)
		for _, id := range all {
			if rng.Intn(density) != 0 {
				continue
			}
			switch rng.Intn(3) {
			case 0:
				kind.seed(w, s, []int64{id}, 0, 1+rng.Intn(3))
				makers[0][id], makers[2][id] = true, true
			case 1:
				kind.seed(w, s, []int64{id}, 1, 1+rng.Intn(3))
				makers[0][id], makers[1][id] = true, true
			default:
				kind.both(w, s, []int64{id}, 1+rng.Intn(3), 1+rng.Intn(3))
				makers[0][id], makers[1][id], makers[2][id] = true, true, true
			}
		}
		sets := nestedFamily(rng, n)
		if run%2 == 1 {
			sets, _ = randomFamily(rng, int64(n), 2+rng.Intn(4))
		}
		for g, members := range sets {
			ofAll := make([]int64, len(members))
			for i, m := range members {
				ofAll[i] = all[m]
			}
			sets[g] = ofAll
			w.group(fmt.Sprintf("Seeded Group %d", g), ofAll)
		}
		r := w.made(limit)
		if r.Suppressed {
			continue
		}
		for f := range madeFamilyNames {
			if madeFamilies(kind.of(r.Workspace))[f].Status != StatusShown {
				continue
			}
			shown := make([]bool, len(sets))
			for i, g := range r.Groups {
				shown[i] = g.Status == StatusShown && madeFamilies(kind.of(g.Figures))[f].Status == StatusShown
			}
			if combo, bad := leakingCombination(all, sets, shown, makers[f], limit); bad {
				t.Fatalf("run %d, N=%d, %s %s: shown %v, the combination %v isolates a few people", run, limit, kind.name, madeFamilyNames[f], shown, combo)
			}
			checked++
		}
	}
	if checked == 0 {
		t.Fatal("every seeded report was suppressed whole or had no workspace figure, so nothing was checked")
	}
}
