//go:build unix

package cliaccounts

import (
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

func TestAConversationThatAllowsEverythingIsNotSentToARestrictedComputer(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	if _, err := e.db.Exec(`UPDATE conversations SET cli_permissions = 'allow_all' WHERE id = ?`, conv); err != nil {
		t.Fatal(err)
	}
	e.link().limited.Store(true)
	d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"}))
	if d.Status != cliworker.StatusFailed || d.Text != cliworker.ErrAsksAlways.Error() {
		t.Fatalf("done = %+v", d)
	}
	if e.rows() != 0 {
		t.Fatalf("%d turns were recorded", e.rows())
	}
	if _, err := e.db.Exec(`UPDATE conversations SET cli_permissions = 'ask' WHERE id = ?`, conv); err != nil {
		t.Fatal(err)
	}
	if d := done(e.turn(conv, turnBody{Turn: "t2", CLI: "claude", Model: "default", Prompt: "hello"})); d.Status != cliworker.StatusOK {
		t.Fatalf("a conversation that asks: %+v", d)
	}
}

func TestAChangeFromARestrictedComputerWaitsForItsOwnerUnderAllowAll(t *testing.T) {
	c := newComputerTools(t)
	c.allowAll()
	admit := c.admit(c.token, c.n.id)
	c.link().limited.Store(true)
	if w := c.post(admit, c.writeCall("restricted.md")); w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), string(apierr.CodeNodeToolApproval)) {
		t.Fatalf("a change: %d %s", w.Code, w.Body)
	}
	if !ran(c.post(admit, listSpacesCall())) {
		t.Fatal("a tool that only reads did not run")
	}
}

func TestAChangeIsCheckedAgainWhenTheComputerTurnsOutToBeRestricted(t *testing.T) {
	c := newComputerTools(t)
	c.allowAll()
	admit, _ := c.changeAfterAdmission(c.admit(c.token, c.n.id), 2, func() { c.link().limited.Store(true) })
	if w := c.post(admit, c.writeCall("late.md")); !c.refusedAfterCheck(w) {
		t.Fatalf("the change ran: %d %s", w.Code, w.Body)
	}
}
