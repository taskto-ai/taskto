package agentpolicy

import (
	"context"
	"slices"
	"testing"
)

func TestDeniedSpacesAnswersTheLiveDeniedSpacesOfOneWorkspaceInOneRead(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	second := w.space(w.ws, "Second")
	elsewhere := w.space(w.other, "Elsewhere")
	got, err := w.svc.DeniedSpaces(ctx, w.ws)
	if err != nil || len(got) != 0 {
		t.Fatalf("under no policy = %v, %v", got, err)
	}
	if _, _, err := w.svc.Save(ctx, w.ws, w.ann, update(0, func(p *Policy) {
		p.DeniedSpaces = []SpaceRef{w.ref(w.shared), w.ref(second)}
	})); err != nil {
		t.Fatal(err)
	}
	got, err = w.svc.DeniedSpaces(ctx, w.ws)
	slices.Sort(got)
	if err != nil || !slices.Equal(got, []int64{w.shared, second}) {
		t.Fatalf("denied = %v, %v", got, err)
	}
	if _, _, err := w.svc.Save(ctx, w.other, w.bob, update(0, func(p *Policy) { p.DeniedSpaces = []SpaceRef{w.ref(elsewhere)} })); err != nil {
		t.Fatal(err)
	}
	if other, err := w.svc.DeniedSpaces(ctx, w.other); err != nil || !slices.Equal(other, []int64{elsewhere}) {
		t.Fatalf("another workspace's denied spaces = %v, %v", other, err)
	}
	if again, err := w.svc.DeniedSpaces(ctx, w.ws); err != nil || slices.Contains(again, elsewhere) {
		t.Fatalf("a workspace sees another's denied space: %v, %v", again, err)
	}
}

func TestDeniedSpacesLeavesOutASpaceThatLaterHasADeniedSpacesID(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	gone := w.space(w.ws, "Gone")
	if _, _, err := w.svc.Save(ctx, w.ws, w.ann, update(0, func(p *Policy) { p.DeniedSpaces = []SpaceRef{w.ref(gone)} })); err != nil {
		t.Fatal(err)
	}
	w.exec(`DELETE FROM spaces WHERE id = ?`, gone)
	reborn := w.space(w.ws, "Reborn")
	if reborn != gone {
		t.Skipf("SQLite gave the new space id %d, not %d: nothing to tell apart", reborn, gone)
	}
	if got, err := w.svc.DeniedSpaces(ctx, w.ws); err != nil || len(got) != 0 {
		t.Fatalf("the new space is denied: %v, %v", got, err)
	}
}
