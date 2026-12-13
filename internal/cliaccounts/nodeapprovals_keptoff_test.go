//go:build unix

package cliaccounts

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/apierr"
)

func (c *computerTools) setOffline(space int64, on bool) {
	c.t.Helper()
	c.exec(`UPDATE spaces SET offline_downloads = ? WHERE id = ?`, on, space)
}

func (c *computerTools) approvalRows() int {
	c.t.Helper()
	var n int
	if err := c.db.QueryRow(`SELECT count(*) FROM node_tool_approvals`).Scan(&n); err != nil {
		c.t.Fatal(err)
	}
	return n
}

func (c *computerTools) changeIn(space int64, path string) string {
	c.t.Helper()
	b, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": map[string]any{
		"name": "write_doc", "arguments": map[string]any{"space_id": space, "path": path, "content": "# From the computer\n"}}})
	if err != nil {
		c.t.Fatal(err)
	}
	return string(b)
}

func keptOffRefusal(body string) bool {
	return strings.Contains(body, string(apierr.CodeSpaceKeptOffComputers))
}

func TestAChangeToASpaceKeptOffComputersIsRefusedBeforeTheOwnerIsAsked(t *testing.T) {
	c := newComputerTools(t)
	admit := c.admit(c.token, c.n.id)
	c.setOffline(c.space, false)

	w := c.post(admit, c.writeCall("kept-off.md"))
	if w.Code != http.StatusOK || !keptOffRefusal(w.Body.String()) {
		t.Fatalf("a change to a space kept off computers: %d %s", w.Code, w.Body)
	}
	if code, id := structured(w); code == string(apierr.CodeNodeToolApproval) || id != "" {
		t.Fatalf("the owner was asked: %s %s", code, id)
	}
	if n := c.approvalRows(); n != 0 {
		t.Fatalf("%d approvals recorded for a change that is refused", n)
	}
	if ran(w) {
		t.Fatal("the change ran")
	}
}

func TestAnApprovalIsNotUsedUpByACallToASpaceKeptOffComputersMidTurn(t *testing.T) {
	c := newComputerTools(t)
	admit := c.admit(c.token, c.n.id)
	id := c.ask(admit, c.writeCall("mid-turn.md"))
	if err := c.answer(id, true); err != nil {
		t.Fatal(err)
	}

	c.setOffline(c.space, false)
	w := c.postApproved(admit, c.writeCall("mid-turn.md"), id)
	if !keptOffRefusal(w.Body.String()) || ran(w) {
		t.Fatalf("an approved change after an admin turned offline downloads off: %d %s", w.Code, w.Body)
	}
	if state := c.state(id); state != "allowed" {
		t.Fatalf("the approval is %q after a refused call, want it left allowed", state)
	}

	c.setOffline(c.space, true)
	w = c.postApproved(admit, c.writeCall("mid-turn.md"), id)
	if !ran(w) {
		t.Fatalf("the approval did not carry the change once the space allowed computers again: %d %s", w.Code, w.Body)
	}
	if state := c.state(id); state != "used" {
		t.Fatalf("the approval is %q after the change ran, want used", state)
	}
}

func TestAChangeToASpaceWithOfflineDownloadsOnStillWaitsForTheOwner(t *testing.T) {
	c := newComputerTools(t)
	admit := c.admit(c.token, c.n.id)

	for _, off := range []bool{false, true} {
		c.setOffline(c.space, !off)
		w := c.post(admit, c.writeCall("flip.md"))
		code, _ := structured(w)
		switch {
		case off && !keptOffRefusal(w.Body.String()):
			t.Fatalf("read fresh with downloads off: %d %s", w.Code, w.Body)
		case !off && (w.Code != http.StatusConflict || code != string(apierr.CodeNodeToolApproval)):
			t.Fatalf("with downloads on the owner is asked: %d %s", w.Code, w.Body)
		}
	}
	if n := c.approvalRows(); n != 1 {
		t.Fatalf("%d approvals recorded across the two calls, want the one asked while allowed", n)
	}
}

func TestAChangeToASpaceTheOwnerCannotReadIsStillNotFoundNotKeptOff(t *testing.T) {
	c := newComputerTools(t)
	admit := c.admit(c.token, c.n.id)
	theirs := c.privateSpace(c.other)
	c.setOffline(theirs, false)

	id := c.ask(admit, c.changeIn(theirs, "nope.md"))
	if err := c.answer(id, true); err != nil {
		t.Fatal(err)
	}
	w := c.postApproved(admit, c.changeIn(theirs, "nope.md"), id)
	if keptOffRefusal(w.Body.String()) || ran(w) || !strings.Contains(w.Body.String(), "not found") {
		t.Fatalf("a space the owner can't read: %d %s", w.Code, w.Body)
	}
}

func TestACallNeedingNoApprovalIsRefusedAKeptOffSpaceByTheToolAsBefore(t *testing.T) {
	c := newComputerTools(t)
	admit := c.admit(c.token, c.n.id)
	c.setOffline(c.space, false)

	if w := c.post(admit, c.readCall("any.md")); !keptOffRefusal(w.Body.String()) || ran(w) {
		t.Fatalf("a read tool: %d %s", w.Code, w.Body)
	}
	c.allowAll()
	if w := c.post(admit, c.writeCall("any.md")); !keptOffRefusal(w.Body.String()) || ran(w) {
		t.Fatalf("a change under allow all: %d %s", w.Code, w.Body)
	}
	if n := c.approvalRows(); n != 0 {
		t.Fatalf("%d approvals recorded", n)
	}
}
