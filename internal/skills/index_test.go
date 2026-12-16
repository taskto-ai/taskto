package skills

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func skill(scope Scope, space int64, name string) Skill {
	s := Skill{Scope: scope, Name: name, Title: "Title of " + name, Description: "when to use " + name, Body: "body of " + name, Enabled: true}
	if scope == ScopeSpace {
		s.SpaceID = &space
	}
	return s
}

func lines(index string) []string {
	return strings.Split(strings.TrimSuffix(index, "\n"), "\n")
}

func TestIndexListsTheMostSpecificFirst(t *testing.T) {
	index := RenderIndex([]Skill{
		skill(ScopeWorkspace, 0, "wide"),
		skill(ScopeSpace, 9, "team-b"),
		skill(ScopeUser, 0, "mine"),
		skill(ScopeSpace, 4, "team-a"),
	})
	got := lines(index)
	want := []string{
		"- mine (yours): Title of mine. when to use mine",
		"- team-a (space): Title of team-a. when to use team-a",
		"- team-b (space): Title of team-b. when to use team-b",
		"- wide (workspace): Title of wide. when to use wide",
	}
	if len(got) != len(want) {
		t.Fatalf("index = %q", index)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("line %d = %q, want %q", i, got[i], want[i])
		}
	}
}

func TestAMoreSpecificSkillShadowsTheSameNameOfALessSpecificOne(t *testing.T) {
	all := []Skill{skill(ScopeWorkspace, 0, "quote"), skill(ScopeSpace, 4, "quote"), skill(ScopeUser, 0, "quote"), skill(ScopeSpace, 3, "other")}
	all[0].Body, all[1].Body, all[2].Body = "workspace body", "space body", "user body"
	index := RenderIndex(all)
	if n := strings.Count(index, "quote ("); n != 1 || !strings.Contains(index, "quote (yours)") {
		t.Fatalf("index = %q", index)
	}
	got, ok := Find(all, "quote")
	if !ok || got.Scope != ScopeUser || got.Body != "user body" {
		t.Fatalf("Find = %+v, %v", got, ok)
	}
	withoutMine, _ := Find(all[:2], "quote")
	if withoutMine.Scope != ScopeSpace {
		t.Fatalf("without the user's own, Find = %+v", withoutMine)
	}
}

func TestTheSameNameInTwoSpacesGivesTheLowerSpaceID(t *testing.T) {
	all := []Skill{skill(ScopeSpace, 8, "quote"), skill(ScopeSpace, 3, "quote")}
	got, _ := Find(all, "quote")
	if *got.SpaceID != 3 || strings.Count(RenderIndex(all), "quote (") != 1 {
		t.Fatalf("Find = %+v", got)
	}
}

func TestADisabledSkillIsNotInTheIndex(t *testing.T) {
	off := skill(ScopeUser, 0, "off")
	off.Enabled = false
	if index := RenderIndex([]Skill{off}); index != "" {
		t.Fatalf("index = %q", index)
	}
	if _, ok := Find([]Skill{off}, "off"); ok {
		t.Fatal("a disabled skill was found")
	}
}

func TestTheIndexHoldsAtMostFiftySkills(t *testing.T) {
	var all []Skill
	for i := range MaxIndexSkills + 10 {
		all = append(all, skill(ScopeUser, 0, fmt.Sprintf("skill-%03d", i)))
	}
	index := RenderIndex(all)
	if n := len(lines(index)); n != MaxIndexSkills {
		t.Fatalf("%d lines", n)
	}
	if !strings.Contains(index, "skill-049") || strings.Contains(index, "skill-050") {
		t.Fatalf("index cut in the wrong place: %q", index)
	}
}

func TestTheIndexHoldsAtMostEightKiBAndNeverCutsALine(t *testing.T) {
	var all []Skill
	for i := range MaxIndexSkills {
		s := skill(ScopeUser, 0, fmt.Sprintf("skill-%03d", i))
		s.Description = strings.Repeat("d", 290)
		all = append(all, s)
	}
	index := RenderIndex(all)
	if len(index) > MaxIndexBytes || len(index) < MaxIndexBytes-400 {
		t.Fatalf("%d bytes", len(index))
	}
	got := lines(index)
	if len(got) >= MaxIndexSkills {
		t.Fatalf("%d lines fit 8 KiB", len(got))
	}
	for _, line := range got {
		if !strings.HasSuffix(line, strings.Repeat("d", 290)) {
			t.Fatalf("a line was cut: %q", line)
		}
	}
}

func TestTheIndexIsTheSameForTheSameSkills(t *testing.T) {
	a := []Skill{skill(ScopeUser, 0, "a"), skill(ScopeWorkspace, 0, "b"), skill(ScopeSpace, 2, "c")}
	b := []Skill{a[2], a[0], a[1]}
	if RenderIndex(a) != RenderIndex(b) || RenderIndex(a) == "" {
		t.Fatalf("%q != %q", RenderIndex(a), RenderIndex(b))
	}
}

func TestAnEmptyListHasNoIndex(t *testing.T) {
	if RenderIndex(nil) != "" {
		t.Fatal("an index of nothing")
	}
}

func TestStoreIndexIsTheOwnersAndNobodyElses(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.create(w.owner(ScopeUser, w.ann, 0), w.ann, "ann-private")
	w.create(w.owner(ScopeUser, w.bob, 0), w.bob, "bob-private")
	w.create(w.owner(ScopeSpace, 0, w.secret), w.ann, "secret-notes")
	w.create(w.owner(ScopeSpace, 0, w.team), w.bob, "team-notes")
	w.create(w.owner(ScopeWorkspace, 0, 0), w.ann, "everyone")

	bobs := w.store.Index(ctx, w.ws, w.bob, 0)
	for _, want := range []string{"bob-private (yours)", "team-notes (space)", "everyone (workspace)"} {
		if !strings.Contains(bobs, want) {
			t.Errorf("bob's index lacks %q: %q", want, bobs)
		}
	}
	for _, leaked := range []string{"ann-private", "secret-notes"} {
		if strings.Contains(bobs, leaked) {
			t.Errorf("bob's index has %q: %q", leaked, bobs)
		}
	}
	if got := w.store.Index(ctx, w.ws, w.dave, 0); got != "" {
		t.Errorf("someone who is not a member got %q", got)
	}
	if got := w.store.Index(ctx, w.other, w.ann, 0); got != "" {
		t.Errorf("a member of another workspace got %q", got)
	}
}
