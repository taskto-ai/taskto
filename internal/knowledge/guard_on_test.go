//go:build dbguard

package knowledge

import (
	"testing"

	"taskto.ai/taskto/internal/db/dbtest"
)

func TestTheGuardSeesTheCheckOfASpaceThatATestLeavesOut(t *testing.T) {
	dbtest.EndsTheRun(t, "dbtest.HoldOne", "knowledge.(*Store).hasRow", func() {
		s, _ := newStore(t, Options{})
		dbtest.HoldOne(t)
		_, _ = s.Read(ctx, writable(1), "a.md", "")
	})
}
