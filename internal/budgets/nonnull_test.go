package budgets

import (
	"context"
	"testing"

	"taskto.ai/taskto/internal/apitypes/nonnull"
)

func TestBudgetListsAreNeverNil(t *testing.T) {
	w := newWorld(t)
	empty, err := w.svc.Overview(context.Background(), w.other+100)
	if err != nil {
		t.Fatal(err)
	}
	nonnull.Require(t, empty)
	filled, err := w.svc.Overview(context.Background(), w.ws)
	if err != nil {
		t.Fatal(err)
	}
	nonnull.Require(t, filled)
}
