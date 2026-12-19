package usageprices

import (
	"context"
	"testing"

	"taskto.ai/taskto/internal/apitypes/nonnull"
)

func TestUsagePriceListsAreNeverNil(t *testing.T) {
	w := newWorld(t)
	empty, err := w.svc.Table(context.Background(), w.ws, 0)
	if err != nil {
		t.Fatal(err)
	}
	nonnull.Require(t, empty)
	none, err := w.svc.Estimate(context.Background(), w.ws, "", "")
	if err != nil {
		t.Fatal(err)
	}
	nonnull.Require(t, none)
	saved, err := w.put(0, "")
	if err != nil {
		t.Fatal(err)
	}
	nonnull.Require(t, saved)
}
