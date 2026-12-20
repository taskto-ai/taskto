package legalholds

import (
	"context"
	"testing"

	"taskto.ai/taskto/internal/apitypes/nonnull"
)

func TestLegalHoldListsAreNeverNil(t *testing.T) {
	w := newWorld(t)
	empty, err := w.svc.List(context.Background(), w.ws, "")
	if err != nil {
		t.Fatal(err)
	}
	nonnull.Require(t, empty)
	w.place(w.ws, w.ann, Input{Kind: KindAuditRange, From: ptr("2026-01-01T00:00:00.000Z")})
	filled, err := w.svc.List(context.Background(), w.ws, "")
	if err != nil {
		t.Fatal(err)
	}
	nonnull.Require(t, filled)
}
