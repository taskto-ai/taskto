//go:build unix

package cliaccounts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"taskto.ai/taskto/internal/apierr"
)

func TestAnApprovedWriteIsRefusedWhenItsSpaceIsMadeAgainAfterTheClaim(t *testing.T) {
	for _, at := range []int{1, 2} {
		t.Run(fmt.Sprintf("check %d", at), func(t *testing.T) {
			c := newComputerTools(t)
			plain := c.admit(c.token, c.n.id)
			call := c.writeCall("remade.md")
			id := c.allowed(plain, call)
			admit, _ := c.changeAfterAdmission(plain, at, func() { c.remakeSpace(c.space) })
			w := c.postApproved(admit, call, id)
			if !c.refusedAfterCheck(w) {
				t.Fatalf("the change reached a space made again after the claim: %d %s", w.Code, w.Body)
			}
			c.allowAll()
			if r := c.post(c.admit(c.token, c.n.id), c.readCall("remade.md")); ran(r) {
				t.Fatalf("a document is in the new space: %s", r.Body)
			}
		})
	}
}

func TestEveryTypedSpaceOfACallIsPartOfItsTargets(t *testing.T) {
	c := newComputerTools(t)
	other := c.privateSpace(c.other)
	targets := func(args string) string {
		got, err := approvalTargets(context.Background(), c.db, json.RawMessage(args))
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	board := fmt.Sprintf(`{"space_id":%d,"board":{"space_id":%d,"board_id":1}}`, c.space, other)
	before := targets(board)
	if !strings.Contains(before, fmt.Sprintf("board.space_id=%d:", other)) || !strings.Contains(before, fmt.Sprintf("space_id=%d:", c.space)) {
		t.Fatalf("the board's space is not a target: %q", before)
	}
	c.remakeSpace(other)
	if after := targets(board); after == before {
		t.Fatalf("a board's space made again under its id is the same target: %q", after)
	}
	exact := targets(fmt.Sprintf(`{"space_id":%d}`, c.space))
	for _, spelled := range []string{"Space_ID", "SPACE_ID", "space_Id"} {
		if got := targets(fmt.Sprintf(`{%q:%d}`, spelled, c.space)); got != exact {
			t.Errorf("%s binds %q, want %q", spelled, got, exact)
		}
	}
	if got := targets(fmt.Sprintf(`{"DESTINATION_space_id":%d}`, c.space)); !strings.HasPrefix(got, "destination_space_id=") {
		t.Errorf("a destination spelled in capitals binds %q", got)
	}
}

func TestADeleteIsOnlyAskedForTheVersionTheModelRead(t *testing.T) {
	c := newComputerTools(t)
	admit := c.admit(c.token, c.n.id)
	version := strings.Repeat("0", 40)
	for name, args := range map[string]map[string]any{
		"no version":      {"space_id": c.space, "path": "gone.md"},
		"an empty one":    {"space_id": c.space, "path": "gone.md", "base_version": ""},
		"a null one":      {"space_id": c.space, "path": "gone.md", "base_version": nil},
		"another spelled": {"space_id": c.space, "path": "gone.md", "Base_Version": ""},
		"a number":        {"space_id": c.space, "path": "gone.md", "base_version": 123},
	} {
		raw, _ := json.Marshal(args)
		if _, err := admit(context.Background(), "delete_doc", raw); !errors.Is(err, errApprovalBase) || c.rows(c.execution) != 0 {
			t.Errorf("%s: %v, %d rows", name, err, c.rows(c.execution))
		}
	}
	if id := c.ask(admit, c.docCall("delete_doc", map[string]any{"space_id": c.space, "path": "gone.md", "base_version": version})); c.state(id) != "pending" {
		t.Fatalf("a delete that names the version is %q", c.state(id))
	}
}

func TestNoQuestionIsAskedUntilTheApprovalsAreServed(t *testing.T) {
	c := newComputerTools(t)
	c.svc.approvals.Store(false)
	admit := c.admit(c.token, c.n.id)
	w := c.post(admit, c.writeCall("off.md"))
	code, id := structured(w)
	if ran(w) || code != string(apierr.CodeNodeToolApproval) || id != "" || c.rows(c.execution) != 0 {
		t.Fatalf("a change with approvals off: %d %s, %d rows", w.Code, w.Body, c.rows(c.execution))
	}
	if r := c.post(admit, c.readCall("off.md")); !ran(r) && !strings.Contains(r.Body.String(), "not found") {
		t.Fatalf("a read is refused: %s", r.Body)
	}
	if c.svc.ServeNodeApprovals() == nil {
		t.Fatal("serving gives no poll")
	}
	if id := c.ask(admit, c.writeCall("off.md")); c.state(id) != "pending" {
		t.Fatalf("served, the question is %q", c.state(id))
	}
}

func TestTheClaimStandsOnTheLiveTurnItself(t *testing.T) {
	c := newComputerTools(t)
	admit := c.admit(c.token, c.n.id)
	call := c.writeCall("live.md")
	id := c.allowed(admit, call)
	c.exec(`DROP TRIGGER node_tool_approvals_turn_ended`)
	c.exec(`UPDATE node_turns SET ended_at = started_at, end_kind = 'stopped' WHERE execution = ?`, c.execution)
	args := json.RawMessage(`{"content":"# From the computer\n","path":"live.md","space_id":` + fmt.Sprint(c.space) + `}`)
	claims := nodeToolsClaims{Node: c.n.id, Execution: c.execution, User: c.owner.id, Workspace: c.ws, Conversation: c.conv,
		Identity: c.identity(c.owner.id), Nonce: c.row.nonce, Deadline: c.row.deadlineAt}
	targets, err := approvalTargets(context.Background(), c.db, args)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := c.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := claimApproval(context.Background(), tx, claims, id, "write_doc", approvalHash("write_doc", args), targets, time.Now().UnixMilli()); !errors.Is(err, errApprovalNotValid) {
		t.Fatalf("a call was claimed on a turn that is over: %v", err)
	}
}

func TestTheTargetsOfAQuestionAreBoundedByTheTable(t *testing.T) {
	c := newComputerTools(t)
	now := time.Now().UnixMilli()
	if err := c.insertQuestion("na_"+hexOf(32, "a"), c.execution, "write_doc", hexOf(64, "b"), strings.Repeat("x", 257), "", "pending", now, now+60000); err == nil {
		t.Fatal("targets of 257 bytes were written")
	}
	if err := c.insertQuestion("na_"+hexOf(32, "a"), c.execution, "write_doc", hexOf(64, "b"), strings.Repeat("x", 256), "", "pending", now, now+60000); err != nil {
		t.Fatal(err)
	}
}

func TestAQuestionIsRefusedWhenATargetDoesNotFitWhole(t *testing.T) {
	prefix := strings.Repeat("p", 300)
	summaryOf := func(args map[string]any) (string, bool) {
		raw, _ := json.Marshal(args)
		object, _ := argumentObject(raw)
		return approvalSummary(object, hexOf(64, "a"))
	}
	for _, tool := range []map[string]any{
		{"space_id": 1, "from": prefix + "one.md", "to": prefix + "two.md", "base_version": "v"},
		{"space_id": 1, "path": prefix + "one.md", "base_version": "v"},
	} {
		if summary, ok := summaryOf(tool); ok {
			t.Fatalf("a target was cut and the question was made:\n%s", summary)
		}
	}
	for _, key := range []string{"content", "Content", "CONTENT"} {
		if _, ok := summaryOf(map[string]any{"space_id": 1, "path": prefix[:100] + "one.md", key: strings.Repeat("c", 5000)}); !ok {
			t.Fatalf("a long %s, which is not a target, made the question refused", key)
		}
	}
}

func TestTheSummaryEscapesANestedString(t *testing.T) {
	raw, _ := json.Marshal(map[string]any{"definition": map[string]any{"title": "a\u202eb\nc"}, "list": []string{"x\u2066y"}})
	object, _ := argumentObject(raw)
	summary, ok := approvalSummary(object, hexOf(64, "a"))
	if !ok || !utf8.ValidString(summary) {
		t.Fatalf("%q", summary)
	}
	for _, bad := range []string{"\u202e", "\u2066"} {
		if strings.Contains(summary, bad) {
			t.Errorf("%q is in %q", bad, summary)
		}
	}
	if !strings.Contains(summary, "\\"+"u202e") || !strings.Contains(summary, "\\"+"u2066") {
		t.Fatalf("the control is not shown as an escape: %q", summary)
	}
}

func TestAnApprovalIsForTheDocumentAsItWasNotOneRemovedAndMadeAgain(t *testing.T) {
	for _, removed := range []bool{false, true} {
		t.Run(fmt.Sprintf("removed %v", removed), func(t *testing.T) {
			c := newComputerTools(t)
			admit := c.admit(c.token, c.n.id)
			call := c.docCall("delete_doc", map[string]any{"space_id": c.space, "path": "again.md", "base_version": strings.Repeat("0", 40)})
			id := c.allowed(admit, call)
			if removed {
				c.exec(`INSERT INTO document_removals (space_id, space_generation, path) SELECT id, generation, 'again.md' FROM spaces WHERE id = ?`, c.space)
			}
			c.runWith(admit, call, id)
			if used := c.state(id) == "used"; used == removed {
				t.Fatalf("removed %v, and the approval is %q", removed, c.state(id))
			}
			if removed && c.ask(admit, call) == id {
				t.Fatal("a new question was not made for the document made again")
			}
		})
	}
}

func (c *computerTools) recordRemoval(path string) {
	c.t.Helper()
	c.exec(`INSERT INTO document_removals (space_id, space_generation, path) SELECT id, generation, ? FROM spaces WHERE id = ?`, path, c.space)
}

func TestEveryRemovalOfAPathChangesWhatAnApprovalIsFor(t *testing.T) {
	version := strings.Repeat("0", 40)
	t.Run("the source of a move", func(t *testing.T) {
		c := newComputerTools(t)
		admit := c.admit(c.token, c.n.id)
		call := c.docCall("move_doc", map[string]any{"space_id": c.space, "from": "src.md", "to": "dst.md", "base_version": version})
		id := c.allowed(admit, call)
		c.recordRemoval("src.md")
		c.runWith(admit, call, id)
		if c.state(id) == "used" {
			t.Fatal("an approval was used after its source was removed")
		}
	})
	t.Run("a second removal", func(t *testing.T) {
		c := newComputerTools(t)
		admit := c.admit(c.token, c.n.id)
		call := c.docCall("delete_doc", map[string]any{"space_id": c.space, "path": "twice.md", "base_version": version})
		c.recordRemoval("twice.md")
		id := c.allowed(admit, call)
		c.recordRemoval("twice.md")
		c.runWith(admit, call, id)
		if c.state(id) == "used" {
			t.Fatal("an approval was used after a second removal of its path")
		}
	})
	t.Run("a removal after the claim", func(t *testing.T) {
		c := newComputerTools(t)
		plain := c.admit(c.token, c.n.id)
		call := c.docCall("delete_doc", map[string]any{"space_id": c.space, "path": "late.md", "base_version": version})
		id := c.allowed(plain, call)
		admit, _ := c.changeAfterAdmission(plain, 1, func() { c.recordRemoval("late.md") })
		if w := c.postApproved(admit, call, id); !c.refusedAfterCheck(w) {
			t.Fatalf("the call ran after its path was removed: %d %s", w.Code, w.Body)
		}
	})
}
