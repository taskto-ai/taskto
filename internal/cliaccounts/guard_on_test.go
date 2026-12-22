//go:build dbguard

package cliaccounts

import (
	"testing"

	"taskto.ai/taskto/internal/db/dbtest"
)

func TestTheGuardSeesTheRuleOfLocalModeInAModeThatAsksNothing(t *testing.T) {
	dbtest.EndsTheRun(t, "dbtest.HoldOne", "cliaccounts.(*Service).Usable", func() {
		s := &Service{mode: Container}
		dbtest.HoldOne(t)
		_ = s.Usable(t.Context())
	})
}
