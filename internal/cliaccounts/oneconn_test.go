//go:build unix

package cliaccounts

import (
	"testing"

	"taskto.ai/taskto/internal/db/dbtest"
)

func TestAComputersApprovedCallRunsOnAPoolOfOneConnection(t *testing.T) {
	c := newComputerTools(t)
	dbtest.OnOneConnection(t, c.db, func() {
		admit := c.admit(c.token, c.n.id)
		call := c.writeCall("one.md")
		id := c.allowed(admit, call)
		if !c.runWith(admit, call, id) {
			t.Error("the allowed call did not run")
		}
		if got := c.state(id); got != "used" {
			t.Errorf("the approval is %q", got)
		}
	})
}
