package adoption

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func (w *world) minutesPerTurn(minutes int64) {
	w.t.Helper()
	w.exec(`INSERT INTO adoption_settings (workspace_id, min_group_size, minutes_per_turn, version) VALUES (?, 5, ?, 1)`, w.ws, minutes)
}

func TestWithTheMinutesUnsetNoFigureIsInTheReplyAtAll(t *testing.T) {
	w := newWorld(t)
	all := w.people(20)
	w.turns(w.ws, ids(0, 10, all), day, "cli", 2, 1, 1)
	w.group("Team", ids(0, 10, all))
	r := w.usage(5)
	if r.Workspace.Estimate != nil || r.Groups[0].Figures.Estimate != nil {
		t.Fatalf("estimate = %+v, %+v", r.Workspace.Estimate, r.Groups[0].Figures.Estimate)
	}
	body, _ := json.Marshal(r)
	if strings.Contains(string(body), "estimate") || strings.Contains(string(body), "minutes") {
		t.Fatalf("an unset estimate is in %s", body)
	}
}

func TestTheEstimateIsTheTurnsTimesTheMinutesAndSaysItIsAnEstimate(t *testing.T) {
	w := newWorld(t)
	all := w.people(20)
	w.turns(w.ws, ids(0, 10, all), day, "cli", 3, 1, 1)
	w.turns(w.ws, ids(0, 5, all), "2026-12-16", "agent", 2, 1, 1)
	w.group("Team", ids(5, 15, all))
	w.minutesPerTurn(7)
	r := w.usage(5)
	want := Estimate{Basis: BasisEstimate, MinutesPerTurn: 7, Turns: 40, Minutes: 280}
	if r.Workspace.Estimate == nil || *r.Workspace.Estimate != want {
		t.Fatalf("workspace estimate = %+v, want %+v", r.Workspace.Estimate, want)
	}
	if value(t, r.Workspace.Turns) != r.Workspace.Estimate.Turns {
		t.Fatalf("the estimate's turns are not the shown turns")
	}
	g := r.Groups[0].Figures.Estimate
	if g == nil || g.Basis != BasisEstimate || g.Turns != 15 || g.Minutes != 105 || g.MinutesPerTurn != 7 {
		t.Fatalf("group estimate = %+v", g)
	}
}

func TestAnEstimateThatOverflowsSaturatesAndSaysAtLeast(t *testing.T) {
	const most = int64(9223372036854775807)
	per := int64(2)
	e := NewEstimate(most/2+1, &per)
	if e == nil || e.Minutes != most || !e.AtLeast || e.Basis != BasisEstimate {
		t.Fatalf("estimate = %+v", e)
	}
	exact := NewEstimate(most/2, &per)
	if exact.AtLeast || exact.Minutes != most-1 {
		t.Fatalf("exact = %+v", exact)
	}
	sat := NewEstimate(most, ptr(1))
	if sat.Minutes != most || !sat.AtLeast {
		t.Fatalf("saturated turns = %+v", sat)
	}
	w := newWorld(t)
	all := w.people(20)
	w.turns(w.ws, ids(0, 10, all), day, "cli", most, 1, 1)
	w.turns(w.ws, ids(0, 10, all), "2026-12-16", "cli", most, 1, 1)
	w.minutesPerTurn(240)
	got := w.usage(5).Workspace.Estimate
	if got == nil || got.Turns != most || got.Minutes != most || !got.AtLeast {
		t.Fatalf("workspace estimate = %+v", got)
	}
}

func TestNoEstimateWithoutAValidMinutesOrNegativeTurns(t *testing.T) {
	for _, minutes := range []*int64{nil, ptr(0), ptr(-3)} {
		if NewEstimate(10, minutes) != nil {
			t.Fatalf("estimate for minutes %v", minutes)
		}
	}
	if NewEstimate(-1, ptr(5)) != nil {
		t.Fatal("estimate for negative turns")
	}
	if e := NewEstimate(0, ptr(5)); e == nil || e.Minutes != 0 {
		t.Fatalf("zero turns = %+v", e)
	}
}

func TestAGroupWhoseTurnsAreHiddenGetsNoEstimateAndNothingToRecoverThemFrom(t *testing.T) {
	w := newWorld(t)
	all := w.people(20)
	w.turns(w.ws, ids(0, 10, all), day, "cli", 3, 1, 1)
	w.turns(w.ws, ids(10, 12, all), day, "cli", 9, 1, 1)
	w.group("Small", ids(10, 13, all))
	w.group("Few agent users", ids(0, 10, all), ids(10, 12, all))
	w.group("Shown", ids(2, 12, all))
	w.minutesPerTurn(5)
	r := w.usage(5)
	if r.Workspace.Estimate == nil {
		t.Fatal("the workspace's turns are shown, so is its estimate")
	}
	for i, g := range r.Groups {
		if g.Figures == nil {
			if g.Status != StatusSuppressed {
				t.Fatalf("group %d = %+v", i, g)
			}
			continue
		}
		shown := g.Figures.Turns.Status == StatusShown
		if shown != (g.Figures.Estimate != nil) {
			t.Fatalf("group %d: turns %+v, estimate %+v", i, g.Figures.Turns, g.Figures.Estimate)
		}
		if g.Figures.Estimate != nil && g.Figures.Estimate.Turns != *g.Figures.Turns.Value {
			t.Fatalf("group %d: estimate turns differ from the shown turns", i)
		}
	}
	body, _ := json.Marshal(r)
	for _, hidden := range []string{`"turns":9`, `"turns":18`, `"minutes":45`, `"minutes":90`} {
		if strings.Contains(string(body), hidden) {
			t.Fatalf("%s is in %s", hidden, body)
		}
	}
}

func TestTheWholeWorkspaceBelowTheMinimumHasNoEstimate(t *testing.T) {
	w := newWorld(t)
	all := w.people(4)
	w.turns(w.ws, all, day, "cli", 3, 1, 1)
	w.minutesPerTurn(5)
	r := w.usage(5)
	if !r.Suppressed || r.Workspace != nil {
		t.Fatalf("report = %+v", r)
	}
}

func TestAWorkspaceWithNoOrAllAgentUsersHasNoEstimate(t *testing.T) {
	w := newWorld(t)
	all := w.people(20)
	w.minutesPerTurn(5)
	if r := w.usage(5); r.Workspace.Estimate != nil {
		t.Fatalf("nobody used it: %+v", r.Workspace.Estimate)
	}
	w.turns(w.ws, all, day, "cli", 3, 1, 1)
	if r := w.usage(5); r.Workspace.Estimate != nil {
		t.Fatalf("everybody used it: %+v", r.Workspace.Estimate)
	}
}

func TestNoFieldOutsideTheEstimateIsNamedSavedMinutesOrHours(t *testing.T) {
	seen := map[reflect.Type]bool{}
	var walk func(reflect.Type)
	walk = func(typ reflect.Type) {
		for typ.Kind() == reflect.Pointer || typ.Kind() == reflect.Slice {
			typ = typ.Elem()
		}
		if typ.Kind() != reflect.Struct || seen[typ] || typ == reflect.TypeFor[Estimate]() {
			return
		}
		seen[typ] = true
		for f := range typ.Fields() {
			name := strings.ToLower(f.Name + " " + f.Tag.Get("json"))
			for _, word := range []string{"saved", "minutes", "hours"} {
				if strings.Contains(name, word) {
					t.Errorf("%s.%s names %q outside the estimate", typ.Name(), f.Name, word)
				}
			}
			walk(f.Type)
		}
	}
	walk(reflect.TypeFor[Report]())
	walk(reflect.TypeFor[MadeReport]())
}

func TestTheEstimateHoldsNoPersonalField(t *testing.T) {
	var fields []string
	for f := range reflect.TypeFor[Estimate]().Fields() {
		fields = append(fields, f.Name)
	}
	want := []string{"Basis", "MinutesPerTurn", "Turns", "Minutes", "AtLeast"}
	if !reflect.DeepEqual(fields, want) {
		t.Fatalf("estimate fields = %v, want %v", fields, want)
	}
}
