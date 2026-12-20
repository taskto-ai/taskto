package legalholds

import (
	"context"
	"testing"
)

func TestSpaceInForceFollowsThePlacementAndTheRelease(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	check := func(space, generation int64, want bool) {
		t.Helper()
		got, err := w.svc.SpaceInForce(ctx, space, generation)
		if err != nil || got != want {
			t.Fatalf("SpaceInForce(%d, %d) = %v, %v, want %v", space, generation, got, err, want)
		}
	}
	check(w.team, w.teamGen, false)
	h := w.place(w.ws, w.ann, Input{Kind: KindSpace, SpaceID: &w.team, SpaceGeneration: &w.teamGen})
	check(w.team, w.teamGen, true)
	check(w.team, 0, true)
	check(w.team, w.teamGen+1000, false)
	check(w.foreign, w.scalar(`SELECT generation FROM spaces WHERE id = ?`, w.foreign), false)
	w.place(w.ws, w.ann, Input{Kind: KindAuditRange, From: ptr("2026-01-01T00:00:00.000Z")})
	check(w.private, w.scalar(`SELECT generation FROM spaces WHERE id = ?`, w.private), false)
	if _, err := w.tryRelease(w.ws, w.ann, h.ID); err != nil {
		t.Fatal(err)
	}
	check(w.team, w.teamGen, false)
	check(w.team, 0, false)
}

func TestAHoldDoesNotCoverALaterSpaceThatGetsTheSameID(t *testing.T) {
	w := newWorld(t)
	w.place(w.ws, w.ann, Input{Kind: KindSpace, SpaceID: &w.team, SpaceGeneration: &w.teamGen})
	w.exec(`DELETE FROM spaces WHERE id = ?`, w.team)
	w.exec(`INSERT INTO spaces (id, workspace_id, kind, name) VALUES (?, ?, 'shared', 'Team again')`, w.team, w.ws)
	newGen := w.scalar(`SELECT generation FROM spaces WHERE id = ?`, w.team)
	got, err := w.svc.SpaceInForce(context.Background(), w.team, newGen)
	if err != nil || got {
		t.Fatalf("a hold on an earlier generation covered the space: %v, %v", got, err)
	}
	got, err = w.svc.SpaceInForce(context.Background(), w.team, 0)
	if err != nil || got {
		t.Fatalf("a hold on an earlier generation covered the space asked with no generation: %v, %v", got, err)
	}
}
