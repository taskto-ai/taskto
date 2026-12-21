package starterpacks

import (
	"context"
	"testing"

	"taskto.ai/taskto/internal/apitypes/nonnull"
)

func TestPlanListsAreNeverNil(t *testing.T) {
	w := newWorld(t)
	plan, err := w.svc.Preview(context.Background(), w.ann, w.ws, "team-basics", LocaleEN, nil)
	if err != nil {
		t.Fatal(err)
	}
	nonnull.Require(t, plan)
}

func TestResultListsAreNeverNil(t *testing.T) {
	w := newWorld(t)
	plan := w.preview(w.ann, w.ws)
	result, err := w.svc.Apply(context.Background(), w.ann, w.ws, "team-basics", LocaleEN, nil, plan.Digest)
	if err != nil {
		t.Fatal(err)
	}
	nonnull.Require(t, result)
}
