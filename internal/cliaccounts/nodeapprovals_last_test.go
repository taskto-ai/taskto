//go:build unix

package cliaccounts

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/apierr"
)

type flipOnCall struct {
	inner  agenttools.Rechecker
	at     int
	change func()
	calls  int
}

func (f *flipOnCall) Recheck(ctx context.Context) error {
	f.calls++
	if f.calls == f.at {
		f.change()
	}
	return f.inner.Recheck(ctx)
}

func (c *computerTools) changeAfterAdmission(admit NodeAdmit, at int, change func()) (NodeAdmit, *flipOnCall) {
	var flip flipOnCall
	return func(ctx context.Context, name string, args json.RawMessage) (agenttools.Caller, error) {
		caller, err := admit(ctx, name, args)
		if err != nil {
			return caller, err
		}
		if caller.Last == nil {
			c.t.Fatalf("a change of %s was admitted with nothing to check it again", name)
		}
		flip = flipOnCall{inner: caller.Last, at: at, change: change}
		caller.Last = &flip
		return caller, nil
	}, &flip
}

func (c *computerTools) refusedAfterCheck(w *httptest.ResponseRecorder) bool {
	code, _ := structured(w)
	return !ran(w) && (code == string(apierr.CodeNodeToolApprovalRefused) || strings.Contains(w.Body.String(), errToolsToken.Message) || strings.Contains(w.Body.String(), errToolsConversation.Message))
}

func (c *computerTools) docCall(name string, arguments map[string]any) string {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 5, "method": "tools/call", "params": map[string]any{
		"name": name, "arguments": arguments}})
	return string(b)
}

func TestAnApprovedWriteIsCheckedAgainBeforeTheStoreAndNothingIsWrittenWhenItFails(t *testing.T) {
	version := strings.Repeat("0", 40)
	calls := map[string]func(c *computerTools) string{
		"write_doc": func(c *computerTools) string { return c.writeCall("last.md") },
		"move_doc": func(c *computerTools) string {
			return c.docCall("move_doc", map[string]any{"space_id": c.space, "from": "last.md", "to": "moved.md", "base_version": version})
		},
		"delete_doc": func(c *computerTools) string {
			return c.docCall("delete_doc", map[string]any{"space_id": c.space, "path": "last.md", "base_version": version})
		},
		"restore_doc": func(c *computerTools) string {
			return c.docCall("restore_doc", map[string]any{"space_id": c.space, "path": "last.md", "commit": version, "base_version": version})
		},
	}
	changes := map[string]func(c *computerTools){
		"the turn is stopped after the claim": func(c *computerTools) {
			c.exec(`UPDATE node_turns SET ended_at = started_at, end_kind = 'stopped' WHERE execution = ?`, c.execution)
		},
		"others may post in the conversation after the claim": func(c *computerTools) { c.addParticipant(c.conv) },
		"the approval is gone after the claim": func(c *computerTools) {
			c.exec(`DELETE FROM node_tool_approvals WHERE execution = ?`, c.execution)
		},
	}
	for tool, build := range calls {
		for name, change := range changes {
			t.Run(tool+": "+name, func(t *testing.T) {
				c := newComputerTools(t)
				plain := c.admit(c.token, c.n.id)
				call := build(c)
				id := c.allowed(plain, call)
				admit, _ := c.changeAfterAdmission(plain, 2, func() { change(c) })
				w := c.postApproved(admit, call, id)
				if !c.refusedAfterCheck(w) {
					t.Fatalf("the change was not refused at the last point: %d %s", w.Code, w.Body)
				}
				second := c.secondTurn("t2")
				second.allowAll()
				if r := second.post(second.admit(second.token, second.n.id), second.readCall("last.md")); ran(r) || strings.Contains(r.Body.String(), "From the computer") {
					t.Fatalf("a document is there: %s", r.Body)
				}
			})
		}
	}
}

func TestAChangeUnderAllowAllIsCheckedAgainBeforeTheStoreWhenTheOwnerResetsToAsk(t *testing.T) {
	for _, tool := range []string{"write_doc", "move_doc"} {
		t.Run(tool, func(t *testing.T) {
			c := newComputerTools(t)
			c.allowAll()
			call := c.writeCall("reset.md")
			if tool == "move_doc" {
				call = c.docCall("move_doc", map[string]any{"space_id": c.space, "from": "reset.md", "to": "moved.md", "base_version": strings.Repeat("0", 40)})
			}
			admit, _ := c.changeAfterAdmission(c.admit(c.token, c.n.id), 2, func() { c.setMode("ask") })
			w := c.post(admit, call)
			if !c.refusedAfterCheck(w) {
				t.Fatalf("the change ran after the owner asked to be asked: %d %s", w.Code, w.Body)
			}
			c.allowAll()
			if r := c.post(c.admit(c.token, c.n.id), c.readCall("reset.md")); ran(r) {
				t.Fatalf("a document is there: %s", r.Body)
			}
		})
	}
}

func TestAChangeOfAnotherKindOfToolIsCheckedAgainWhenItIsDispatched(t *testing.T) {
	c := newComputerTools(t)
	c.allowAll()
	admit, _ := c.changeAfterAdmission(c.admit(c.token, c.n.id), 1, func() { c.setMode("ask") })
	w := c.post(admit, c.docCall("create_board", map[string]any{"space_id": c.space, "name": "Late"}))
	if !c.refusedAfterCheck(w) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestACheckThatHoldsLetsTheApprovedCallRunOnce(t *testing.T) {
	c := newComputerTools(t)
	plain := c.admit(c.token, c.n.id)
	call := c.writeCall("holds.md")
	id := c.allowed(plain, call)
	admit, flip := c.changeAfterAdmission(plain, 0, func() {})
	if w := c.postApproved(admit, call, id); !ran(w) {
		t.Fatalf("an approved call did not run: %d %s", w.Code, w.Body)
	}
	if flip.calls != 2 {
		t.Fatalf("the call was checked %d times, want once at dispatch and once before the store", flip.calls)
	}
	if c.state(id) != "used" {
		t.Fatalf("the question is %q", c.state(id))
	}
}

func TestTheAnswerAndTheClaimStandOnTheLiveTurnAndNotOnlyOnTheTriggerThatDeletesItsQuestions(t *testing.T) {
	for _, name := range []string{"the turn is stopped", "the computer is removed", "the workspace is taken off the computer", "the owner is disabled", "the conversation is archived"} {
		t.Run(name, func(t *testing.T) {
			c := newComputerTools(t)
			admit := c.admit(c.token, c.n.id)
			call := c.writeCall("kept.md")
			allowed := c.allowed(admit, call)
			pending := c.ask(admit, c.writeCall("waiting.md"))
			c.exec(`DROP TRIGGER node_tool_approvals_turn_ended`)
			endings[name](c)
			if c.state(pending) != "pending" || c.state(allowed) != "allowed" {
				t.Fatalf("the rows went with the turn: %q, %q", c.state(pending), c.state(allowed))
			}
			if err := c.answer(pending, true); err == nil {
				t.Fatal("an answer was accepted for a turn that is over")
			}
			if c.runWith(admit, call, allowed) || c.state(allowed) != "allowed" {
				t.Fatalf("the call ran or was claimed: %q", c.state(allowed))
			}
		})
	}
}
