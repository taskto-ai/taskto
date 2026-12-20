package skills

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentpolicy/policytest"
)

func (w *world) deny(workspace int64, spaces ...int64) {
	w.t.Helper()
	admin := w.ann
	if workspace == w.other {
		admin = w.dave
	}
	policytest.PutDeniedSpaces(w.t, w.db, agentpolicy.New(w.db), workspace, admin, spaces...)
}

func (w *world) agentSkills(workspace, user int64) []string {
	w.t.Helper()
	all, err := w.store.ForAgent(context.Background(), workspace, user, 0)
	if err != nil {
		w.t.Fatal(err)
	}
	return names(all)
}

func (w *world) personSkills(workspace, user int64) []string {
	w.t.Helper()
	all, err := w.store.ForUser(context.Background(), workspace, user)
	if err != nil {
		w.t.Fatal(err)
	}
	return names(all)
}

func TestADeniedSpacesSkillsAreLeftOutOfTheAgentsAndNotThePersons(t *testing.T) {
	w := newWorld(t)
	w.create(w.owner(ScopeUser, w.bob, 0), w.bob, "mine")
	w.create(w.owner(ScopeWorkspace, 0, 0), w.ann, "everyone")
	w.create(w.owner(ScopeSpace, 0, w.team), w.bob, "team-notes")
	ctx := context.Background()
	all := []string{"space:team-notes", "user:mine", "workspace:everyone"}
	slices.Sort(all)
	index := func() string { return w.store.Index(ctx, w.ws, w.bob, 0) }

	if got := w.agentSkills(w.ws, w.bob); len(got) != 3 || !strings.Contains(index(), "team-notes (space)") {
		t.Fatalf("before the denial the agent has %v, index %q", got, index())
	}

	w.deny(w.ws, w.team)
	got := w.agentSkills(w.ws, w.bob)
	slices.Sort(got)
	if want := []string{"user:mine", "workspace:everyone"}; !slices.Equal(got, want) {
		t.Fatalf("the agent has %v with the space denied, want %v", got, want)
	}
	if idx := index(); strings.Contains(idx, "team-notes") || !strings.Contains(idx, "mine (yours)") || !strings.Contains(idx, "everyone (workspace)") {
		t.Fatalf("index = %q", idx)
	}
	person := w.personSkills(w.ws, w.bob)
	slices.Sort(person)
	if !slices.Equal(person, all) {
		t.Fatalf("the person's own list has %v, want %v", person, all)
	}

	w.deny(w.ws)
	if got := w.agentSkills(w.ws, w.bob); len(got) != 3 || !strings.Contains(index(), "team-notes (space)") {
		t.Fatalf("after the space is allowed again the agent has %v, index %q", got, index())
	}
}

func TestADeniedSpacesSkillDoesNotShadowAnAllowedOneOfTheSameName(t *testing.T) {
	w := newWorld(t)
	w.create(w.owner(ScopeWorkspace, 0, 0), w.ann, "quote")
	w.create(w.owner(ScopeSpace, 0, w.team), w.bob, "quote")
	w.deny(w.ws, w.team)

	all, err := w.store.ForAgent(context.Background(), w.ws, w.bob, 0)
	if err != nil {
		t.Fatal(err)
	}
	found, ok := Find(all, "quote")
	if !ok || found.Scope != ScopeWorkspace {
		t.Fatalf("Find = %+v, %v", found, ok)
	}
}

func TestADeniedSpaceHidesNothingOfAPersonWhoCannotReadItOrOfAnotherWorkspace(t *testing.T) {
	w := newWorld(t)
	w.create(w.owner(ScopeUser, w.ann, 0), w.ann, "ann-own")
	w.create(w.owner(ScopeSpace, 0, w.team), w.bob, "team-notes")
	w.deny(w.ws, w.team)

	if got := w.agentSkills(w.ws, w.ann); !slices.Equal(got, []string{"user:ann-own"}) {
		t.Fatalf("a person outside the denied space has %v", got)
	}
	if got := w.agentSkills(w.ws, w.carol); len(got) != 0 {
		t.Fatalf("carol, who reads the denied space, has %v", got)
	}
}

func TestAPolicyOfAnotherWorkspaceNeverFiltersThisWorkspacesSkills(t *testing.T) {
	w := newWorld(t)
	w.create(w.owner(ScopeSpace, 0, w.team), w.bob, "team-notes")
	away := w.space(w.other, "Away")
	w.join(away, w.dave, "editor")
	o := Owner{Scope: ScopeSpace, WorkspaceID: w.other, SpaceID: away, SpaceGeneration: w.scalar(`SELECT generation FROM spaces WHERE id = ?`, away)}
	if _, err := w.store.Create(context.Background(), o, w.dave, input("away-notes")); err != nil {
		t.Fatal(err)
	}
	w.deny(w.other, away)

	if got := w.agentSkills(w.ws, w.bob); !slices.Equal(got, []string{"space:team-notes"}) {
		t.Fatalf("the agent has %v", got)
	}
	if got := w.agentSkills(w.other, w.dave); len(got) != 0 {
		t.Fatalf("the denied space's own workspace still gives %v", got)
	}
	if got := w.personSkills(w.other, w.dave); !slices.Equal(got, []string{"space:away-notes"}) {
		t.Fatalf("the person's list has %v", got)
	}
}

func TestWorkspaceAndPersonalSkillsAreNeverFilteredBySpaceDenial(t *testing.T) {
	w := newWorld(t)
	w.create(w.owner(ScopeUser, w.bob, 0), w.bob, "mine")
	w.create(w.owner(ScopeWorkspace, 0, 0), w.ann, "everyone")
	w.deny(w.ws, w.team, w.secret)

	got := w.agentSkills(w.ws, w.bob)
	slices.Sort(got)
	if want := []string{"user:mine", "workspace:everyone"}; !slices.Equal(got, want) {
		t.Fatalf("the agent has %v, want %v", got, want)
	}
}

func TestAStoreWithNoPolicyOrAnUnreadableOneGivesTheAgentNoSkills(t *testing.T) {
	w := newWorld(t)
	w.create(w.owner(ScopeUser, w.bob, 0), w.bob, "mine")
	w.create(w.owner(ScopeSpace, 0, w.team), w.bob, "team-notes")
	ctx := context.Background()

	bare := New(w.db, w.store.spaces)
	if _, err := bare.ForAgent(ctx, w.ws, w.bob, 0); !errors.Is(err, agentpolicy.ErrNoPolicy) {
		t.Fatalf("a store with no policy gave err = %v", err)
	}
	if got := bare.Index(ctx, w.ws, w.bob, 0); got != "" {
		t.Fatalf("a store with no policy gave the index %q", got)
	}

	broken := New(w.db, w.store.spaces).WithPolicy(policytest.Failing{})
	if _, err := broken.ForAgent(ctx, w.ws, w.bob, 0); err == nil {
		t.Fatal("a policy that can't be read gave skills")
	}
	if got := broken.Index(ctx, w.ws, w.bob, 0); got != "" {
		t.Fatalf("a policy that can't be read gave the index %q", got)
	}
}
