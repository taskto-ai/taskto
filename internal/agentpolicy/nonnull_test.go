package agentpolicy

import (
	"context"
	"testing"

	"taskto.ai/taskto/internal/apitypes/nonnull"
)

func TestAgentPolicyListsAreNeverNil(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	empty, err := w.svc.Get(ctx, w.ws)
	if err != nil {
		t.Fatal(err)
	}
	nonnull.Require(t, empty)
	if _, _, err := w.svc.Save(ctx, w.ws, w.ann, update(0, func(p *Policy) { p.AllowAll = AllowAllNever })); err != nil {
		t.Fatal(err)
	}
	saved, err := w.svc.Get(ctx, w.ws)
	if err != nil {
		t.Fatal(err)
	}
	nonnull.Require(t, saved)
	nonnull.Require(t, Changed{Current: saved})
	nonnull.Require(t, SpaceChoices{Spaces: []SpaceChoice{}})
}
