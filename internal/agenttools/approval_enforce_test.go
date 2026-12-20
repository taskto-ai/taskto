package agenttools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentactivity"
	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentpolicy/policytest"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/toolapproval"
)

func (w *world) chatOf(user, conversation int64) Caller {
	return Caller{Workspace: w.one, User: user, Conversation: conversation, Chat: true}
}

func (w *world) aliceChat() Caller { return w.chatOf(w.alice, w.aliceConv) }

func (w *world) require(classes ...string) {
	w.t.Helper()
	policytest.PutApprovals(w.t, w.policy(), w.one, w.alice, nil, classes, "owner_may")
}

func (w *world) boardArgs(name string) json.RawMessage {
	w.t.Helper()
	raw, err := json.Marshal(map[string]any{"space_id": w.shared, "name": name})
	if err != nil {
		w.t.Fatal(err)
	}
	return raw
}

func (w *world) counting(name string) *atomic.Int64 {
	var ran atomic.Int64
	w.tools.tools[name] = func(context.Context, *call, json.RawMessage) (any, error) {
		ran.Add(1)
		return map[string]any{}, nil
	}
	return &ran
}

func (w *world) invoke(c Caller, name string, args json.RawMessage) error {
	_, err := w.tools.CallContent(context.Background(), c, name, args)
	return err
}

func refusalOf(t *testing.T, err error) *Refusal {
	t.Helper()
	var refused *Refusal
	if !errors.As(err, &refused) {
		t.Fatalf("err = %v, want a refusal", err)
	}
	return refused
}

func (w *world) asked(c Caller, name string, args json.RawMessage) string {
	w.t.Helper()
	refused := refusalOf(w.t, w.invoke(c, name, args))
	if refused.Status != http.StatusConflict || refused.Code != apierr.CodeAgentToolApproval {
		w.t.Fatalf("%s = %d %s %q, want a question", name, refused.Status, refused.Code, refused.Message)
	}
	id, _ := refused.Params["id"].(string)
	if !toolapproval.IsID(id) {
		w.t.Fatalf("the refusal carries id %q", id)
	}
	return id
}

func (w *world) answered(c Caller, id string, allow bool) {
	w.t.Helper()
	if err := w.approvals.Answer(context.Background(), c.Workspace, c.User, c.Conversation, id, allow); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) allowed(c Caller, name string, args json.RawMessage) string {
	w.t.Helper()
	id := w.asked(c, name, args)
	w.answered(c, id, true)
	return id
}

func (w *world) rows(state string) int64 {
	w.t.Helper()
	if state == "" {
		return w.insert(`SELECT count(*) FROM agent_tool_approvals`)
	}
	return w.insert(`SELECT count(*) FROM agent_tool_approvals WHERE state = ?`, state)
}

func (w *world) counter(user int64, kind string) int64 {
	w.t.Helper()
	return w.insert(`SELECT COALESCE(SUM(count), 0) FROM agent_activity_daily WHERE user_id = ? AND kind = ?`, user, kind)
}

func TestNoToolOfAnApprovalClassRunsWithoutALiveApproval(t *testing.T) {
	w := newWorld(t)
	svc := w.policy()
	ran := armProbes(w)
	checked := 0
	for _, class := range agentpolicy.ApprovableClasses() {
		policytest.PutApprovals(t, svc, w.one, w.alice, nil, []string{class}, "owner_may")
		for _, name := range toolNames(w) {
			toolClass, ok := ClassOf(SurfaceAgent, name)
			if !ok || string(toolClass) != class || noApproval(name) {
				continue
			}
			caller := w.chatOf(w.alice, w.conversation(w.one, w.alice))
			before, rows := len(*ran), w.rows("")
			id := w.asked(caller, name, []byte(`{}`))
			if refused := refusalOf(t, w.invoke(caller, name, []byte(`{}`))); refused.Params["id"] != id || refused.Params["class"] != class {
				t.Fatalf("%s asked again: %v", name, refused.Params)
			}
			if len(*ran) != before {
				t.Fatalf("%s ran under %s approval", name, class)
			}
			if got := w.rows(""); got != rows+1 {
				t.Fatalf("%s wrote %d rows, want its one question", name, got-rows)
			}
			w.answered(caller, id, false)
			checked++
		}
	}
	if checked < 50 {
		t.Fatalf("only %d tools were checked", checked)
	}
}

func TestAnApprovalNeverGrantsWhatThePolicyDenies(t *testing.T) {
	w := newWorld(t)
	svc := w.policy()
	real := w.tools.tools["create_board"]
	ran := w.counting("create_board")
	policytest.PutApprovals(t, svc, w.one, w.alice, []string{"write"}, []string{"write"}, "owner_may")
	refusedCoded(t, w.invoke(w.aliceChat(), "create_board", w.boardArgs("Denied")), http.StatusForbidden, apierr.CodeAgentToolDenied)
	if got := w.rows(""); got != 0 || ran.Load() != 0 {
		t.Fatalf("a denied class left %d rows and ran %d calls", got, ran.Load())
	}

	w.require("write")
	id := w.allowed(w.aliceChat(), "create_board", w.boardArgs("Space"))
	policytest.PutDeniedSpaces(t, w.db, svc, w.one, w.alice, w.shared)
	w.tools.tools["create_board"] = real
	if code, out := w.call(w.aliceConv, "create_board", map[string]any{"space_id": w.shared, "name": "Space"}); code != http.StatusForbidden || out["code"] != string(apierr.CodeAgentSpaceDenied) {
		t.Fatalf("create_board in a denied space after an Allow of %s = %d %v", id, code, out)
	}
	if got := w.insert(`SELECT count(*) FROM boards WHERE name = 'Space'`); got != 0 {
		t.Fatalf("a denied space got %d boards", got)
	}
}

func TestAllowAllDoesNotSkipAMandatoryApproval(t *testing.T) {
	w := newWorld(t)
	w.require("write")
	ran := w.counting("create_board")
	w.exec(`UPDATE conversations SET cli_permissions = 'allow_all' WHERE id = ?`, w.aliceConv)
	w.asked(w.aliceChat(), "create_board", w.boardArgs("All"))
	if code, out := w.call(w.aliceConv, "create_board", map[string]any{"space_id": w.shared, "name": "All"}); code != http.StatusConflict || out["code"] != string(apierr.CodeAgentToolApproval) {
		t.Fatalf("allow_all and a mandatory class = %d %v", code, out)
	}
	if ran.Load() != 0 {
		t.Fatal("allow_all ran a call of a mandatory class")
	}
}

func TestAnAllowRunsExactlyOneCallEvenWhenRaced(t *testing.T) {
	w := newWorld(t)
	w.require("write")
	ran := w.counting("create_board")
	args := w.boardArgs("Raced")
	w.allowed(w.aliceChat(), "create_board", args)
	const callers = 12
	errs := make([]error, callers)
	var wg sync.WaitGroup
	for i := range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = w.invoke(w.aliceChat(), "create_board", args)
		}()
	}
	wg.Wait()
	succeeded := 0
	for _, err := range errs {
		if err == nil {
			succeeded++
			continue
		}
		if code := refusalOf(t, err).Code; code != apierr.CodeAgentToolApproval && code != apierr.CodeAgentApprovalBusy {
			t.Fatalf("a losing call was refused with %v", err)
		}
	}
	if ran.Load() != 1 || succeeded != 1 {
		t.Fatalf("%d calls ran and %d succeeded after one Allow, want 1", ran.Load(), succeeded)
	}
	if w.rows("used") != 1 {
		t.Fatalf("%d rows used", w.rows("used"))
	}
}

func TestAnApprovalIsClaimedOnlyForTheCallItWasGivenFor(t *testing.T) {
	deleteArgs := func(w *world) json.RawMessage {
		raw, _ := json.Marshal(map[string]any{"space_id": w.shared, "path": "a.md"})
		return raw
	}
	type step struct {
		name   string
		tool   string
		args   func(*world) json.RawMessage
		before func(*world)
	}
	steps := []step{
		{name: "another tool", tool: "update_board", args: func(w *world) json.RawMessage { return w.boardArgs("One") }},
		{name: "other arguments", tool: "create_board", args: func(w *world) json.RawMessage { return w.boardArgs("Two") }},
		{name: "another target generation", tool: "create_board", args: func(w *world) json.RawMessage { return w.boardArgs("One") },
			before: func(w *world) {
				w.exec(`DELETE FROM spaces WHERE id = ?`, w.shared)
				w.exec(`INSERT INTO spaces (id, workspace_id, kind, name) VALUES (?, ?, 'shared', 'Team')`, w.shared, w.one)
				w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, w.shared, w.alice)
			}},
	}
	for _, s := range steps {
		t.Run(s.name, func(t *testing.T) {
			w := newWorld(t)
			w.require("write")
			boards, cards := w.counting("create_board"), w.counting("update_board")
			w.allowed(w.aliceChat(), "create_board", w.boardArgs("One"))
			if s.before != nil {
				s.before(w)
			}
			w.asked(w.aliceChat(), s.tool, s.args(w))
			if boards.Load()+cards.Load() != 0 {
				t.Fatalf("%s ran under an approval given for another call", s.name)
			}
			if w.rows("allowed") != 1 || w.rows("used") != 0 {
				t.Fatalf("%s used the row: %d allowed, %d used", s.name, w.rows("allowed"), w.rows("used"))
			}
		})
	}
	t.Run("a document made again at the same path", func(t *testing.T) {
		w := newWorld(t)
		w.require("destructive")
		ran := w.counting("delete_doc")
		w.allowed(w.aliceChat(), "delete_doc", deleteArgs(w))
		w.exec(`INSERT INTO document_removals (space_id, space_generation, path) SELECT id, generation, 'a.md' FROM spaces WHERE id = ?`, w.shared)
		w.asked(w.aliceChat(), "delete_doc", deleteArgs(w))
		if ran.Load() != 0 || w.rows("used") != 0 {
			t.Fatalf("a deletion ran against a path removed since the question: %d ran", ran.Load())
		}
	})
	t.Run("key order alone is the same call", func(t *testing.T) {
		w := newWorld(t)
		w.require("write")
		ran := w.counting("create_board")
		w.allowed(w.aliceChat(), "create_board", w.boardArgs("One"))
		reordered := json.RawMessage(fmt.Sprintf(`{"name": "One",   "space_id": %d}`, w.shared))
		if err := w.invoke(w.aliceChat(), "create_board", reordered); err != nil {
			t.Fatalf("the same call with its keys in another order: %v", err)
		}
		if ran.Load() != 1 || w.rows("used") != 1 {
			t.Fatalf("%d ran, %d used", ran.Load(), w.rows("used"))
		}
		if got := w.counter(w.alice, "approval_allowed"); got != 1 {
			t.Fatalf("%d allowed events", got)
		}
		w.asked(w.aliceChat(), "create_board", w.boardArgs("One"))
		if ran.Load() != 1 {
			t.Fatal("a second identical call ran on the one Allow")
		}
	})
}

func TestAnExpiredApprovalRunsNothing(t *testing.T) {
	w := newWorld(t)
	w.require("write")
	ran := w.counting("create_board")
	args := w.boardArgs("Late")
	first := w.allowed(w.aliceChat(), "create_board", args)
	w.clock.Add(int64(toolapproval.Life/time.Millisecond) + 1000)
	if second := w.asked(w.aliceChat(), "create_board", args); second == first {
		t.Fatal("an expired question was asked again under its own id")
	}
	if ran.Load() != 0 {
		t.Fatal("an expired approval ran a call")
	}
	if got := w.counter(w.alice, "approval_expired"); got != 1 {
		t.Fatalf("%d expired events", got)
	}
}

func TestAnApprovalOfAnEndedConversationRunsNothing(t *testing.T) {
	ends := map[string]func(*world){
		"archived": func(w *world) {
			w.exec(`UPDATE conversations SET archived_at = '2026-01-01T00:00:00.000Z' WHERE id = ?`, w.aliceConv)
		},
		"trashed": func(w *world) {
			w.exec(`UPDATE conversations SET trashed_at = 1 WHERE id = ?`, w.aliceConv)
		},
		"shared after the question": func(w *world) {
			w.exec(`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'participant')`, w.aliceConv, w.bob)
		},
		"owner disabled": func(w *world) {
			w.exec(`UPDATE users SET disabled_at = '2026-01-01T00:00:00Z' WHERE id = ?`, w.alice)
		},
		"owner left": func(w *world) {
			w.exec(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, w.one, w.alice)
		},
	}
	for name, end := range ends {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.require("write")
			ran := w.counting("create_board")
			args := w.boardArgs("Ended")
			w.allowed(w.aliceChat(), "create_board", args)
			end(w)
			err := w.invoke(w.aliceChat(), "create_board", args)
			if refused := refusalOf(t, err); refused.Status != http.StatusForbidden {
				t.Fatalf("a call of an ended conversation: %v", err)
			}
			if ran.Load() != 0 || w.rows("used") != 0 || w.rows("") != 0 {
				t.Fatalf("an ended conversation ran %d calls, used %d rows and left %d", ran.Load(), w.rows("used"), w.rows(""))
			}
		})
	}
}

func TestAnApprovalEndedWhileTheToolRanIsNotReportedAsSuccess(t *testing.T) {
	w := newWorld(t)
	w.require("write")
	args := w.boardArgs("Mid")
	w.allowed(w.aliceChat(), "create_board", args)
	w.tools.tools["create_board"] = func(context.Context, *call, json.RawMessage) (any, error) {
		w.exec(`UPDATE conversations SET archived_at = '2026-01-01T00:00:00.000Z' WHERE id = ?`, w.aliceConv)
		return map[string]any{}, nil
	}
	if err := w.invoke(w.aliceChat(), "create_board", args); err == nil {
		t.Fatal("a call whose conversation ended while it ran was reported as done")
	}
}

func TestSharedConversationStaysToollessWithApprovalsOn(t *testing.T) {
	w := newWorld(t)
	w.require("write")
	ran := w.counting("create_board")
	w.exec(`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'participant')`, w.aliceConv, w.bob)
	if code, out := w.call(w.aliceConv, "create_board", map[string]any{"space_id": w.shared, "name": "Shared"}); code != http.StatusForbidden || out["code"] != string(apierr.CodeConversationSharedTools) {
		t.Fatalf("a shared conversation's tool call = %d %v", code, out)
	}
	if err := w.invoke(w.aliceChat(), "create_board", w.boardArgs("Shared")); err == nil || w.rows("") != 0 || ran.Load() != 0 {
		t.Fatalf("a shared conversation was asked about a call: %v, %d rows, %d ran", err, w.rows(""), ran.Load())
	}
}

func TestAPolicyChangeBetweenAskAndClaimIsHonoured(t *testing.T) {
	w := newWorld(t)
	svc := w.policy()
	ran := w.counting("create_board")
	w.require("write")
	args := w.boardArgs("Changed")
	w.allowed(w.aliceChat(), "create_board", args)

	policytest.PutApprovals(t, svc, w.one, w.alice, []string{"write"}, []string{"write"}, "owner_may")
	refusedCoded(t, w.invoke(w.aliceChat(), "create_board", args), http.StatusForbidden, apierr.CodeAgentToolDenied)
	if ran.Load() != 0 || w.rows("used") != 0 || w.rows("") != 1 {
		t.Fatalf("a denied class ran %d calls, used %d rows, has %d rows", ran.Load(), w.rows("used"), w.rows(""))
	}

	policytest.PutApprovals(t, svc, w.one, w.alice, nil, nil, "owner_may")
	if err := w.invoke(w.aliceChat(), "create_board", args); err != nil {
		t.Fatalf("a call whose class lost its requirement: %v", err)
	}
	if ran.Load() != 1 || w.rows("used") != 0 || w.rows("allowed") != 1 {
		t.Fatalf("a lifted requirement ran %d calls and used %d rows", ran.Load(), w.rows("used"))
	}

	w.require("write")
	if err := w.invoke(w.aliceChat(), "create_board", args); err != nil {
		t.Fatalf("the unused Allow, still live: %v", err)
	}
	w.asked(w.aliceChat(), "create_board", args)
	if ran.Load() != 2 {
		t.Fatalf("%d calls ran, the Allow is for one", ran.Load())
	}
}

func TestApprovalCapsHold(t *testing.T) {
	t.Run("pending per conversation", func(t *testing.T) {
		w := newWorld(t)
		w.require("write")
		for i := range toolapproval.MaxPendingPerChat {
			w.asked(w.aliceChat(), "create_board", w.boardArgs(fmt.Sprint("Q", i)))
		}
		refused := refusalOf(t, w.invoke(w.aliceChat(), "create_board", w.boardArgs("Q9")))
		if refused.Status != http.StatusTooManyRequests || refused.Code != apierr.CodeAgentApprovalBusy || refused.Params["class"] != "write" {
			t.Fatalf("the ninth pending question = %d %s", refused.Status, refused.Code)
		}
		if got := w.rows(""); got != toolapproval.MaxPendingPerChat {
			t.Fatalf("%d rows", got)
		}
	})
	t.Run("pending per person", func(t *testing.T) {
		w := newWorld(t)
		w.require("write")
		for c := range toolapproval.MaxPendingPerUser / toolapproval.MaxPendingPerChat {
			conv := w.chatOf(w.alice, w.conversation(w.one, w.alice))
			for i := range toolapproval.MaxPendingPerChat {
				w.asked(conv, "create_board", w.boardArgs(fmt.Sprint("Q", c, "-", i)))
			}
		}
		refused := refusalOf(t, w.invoke(w.chatOf(w.alice, w.conversation(w.one, w.alice)), "create_board", w.boardArgs("More")))
		if refused.Code != apierr.CodeAgentApprovalBusy {
			t.Fatalf("a question over the person's cap = %s", refused.Code)
		}
	})
	t.Run("rows per conversation", func(t *testing.T) {
		w := newWorld(t)
		w.require("write")
		for i := range toolapproval.MaxRowsPerChat {
			w.answered(w.aliceChat(), w.asked(w.aliceChat(), "create_board", w.boardArgs(fmt.Sprint("Q", i))), false)
		}
		if refused := refusalOf(t, w.invoke(w.aliceChat(), "create_board", w.boardArgs("Over"))); refused.Code != apierr.CodeAgentApprovalBusy {
			t.Fatalf("a question over the conversation's rows = %s", refused.Code)
		}
	})
}

func TestARefusedAskCountsOneEventNotAWrite(t *testing.T) {
	w := newWorld(t)
	w.require("write")
	w.tools.activity = agentactivity.New(w.db).Coalescing()
	for i := range toolapproval.MaxPendingPerChat {
		w.asked(w.aliceChat(), "create_board", w.boardArgs(fmt.Sprint("Q", i)))
	}
	if err := w.tools.activity.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	rows, audits := w.rows(""), w.insert(`SELECT count(*) FROM audit_events`)
	activity := w.insert(`SELECT count(*) FROM agent_activity_daily`)
	for range 3 {
		refusedCoded(t, w.invoke(w.aliceChat(), "create_board", w.boardArgs("Over")), http.StatusTooManyRequests, apierr.CodeAgentApprovalBusy)
	}
	if w.rows("") != rows || w.insert(`SELECT count(*) FROM audit_events`) != audits {
		t.Fatal("a refused ask wrote an approval row or an audit event")
	}
	if w.insert(`SELECT count(*) FROM agent_activity_daily`) != activity {
		t.Fatal("a refused ask wrote to the database before the counters were flushed")
	}
	if err := w.tools.activity.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := w.counter(w.alice, "approval_busy"); got != 3 {
		t.Fatalf("%d refused asks counted as busy, want 3", got)
	}
	if got := w.counter(w.alice, "approval_unavailable"); got != 0 {
		t.Fatalf("%d refused asks counted as unavailable", got)
	}
}

func TestADeniedCallIsNotAskedAgainAtOnce(t *testing.T) {
	w := newWorld(t)
	w.require("write")
	ran := w.counting("create_board")
	args := w.boardArgs("No")
	w.answered(w.aliceChat(), w.asked(w.aliceChat(), "create_board", args), false)
	until := w.clock.Load() + int64(toolapproval.DenyHold/time.Millisecond)
	for range 3 {
		refused := refusalOf(t, w.invoke(w.aliceChat(), "create_board", args))
		if refused.Status != http.StatusForbidden || refused.Code != apierr.CodeAgentToolApprovalRefused || refused.Params["class"] != "write" {
			t.Fatalf("a call the owner denied = %d %s", refused.Status, refused.Code)
		}
		if got := refused.Params["until"]; got != time.UnixMilli(until).UTC().Format(time.RFC3339) {
			t.Fatalf("the hold ends at %v, want %d", got, until)
		}
		w.clock.Add(1000)
	}
	if w.rows("") != 1 || ran.Load() != 0 {
		t.Fatalf("a denied call made %d rows and ran %d times", w.rows(""), ran.Load())
	}
	if got := w.counter(w.alice, "approval_denied"); got != 1 {
		t.Fatalf("%d denied events for one decision", got)
	}
	w.clock.Add(int64(toolapproval.DenyHold/time.Millisecond) + 1000)
	w.asked(w.aliceChat(), "create_board", args)
	if w.rows("") != 2 {
		t.Fatalf("%d rows once the hold ended", w.rows(""))
	}
}

func TestAnApprovalOnlyServesAnInteractiveChatOfItsOwner(t *testing.T) {
	w := newWorld(t)
	w.require("write")
	ran := w.counting("create_board")
	args := w.boardArgs("Mine")
	id := w.allowed(w.aliceChat(), "create_board", args)
	policytest.PutApprovals(t, w.policy(), w.two, w.alice, nil, []string{"write"}, "owner_may")
	routine := w.insert(`INSERT INTO conversations (workspace_id, owner_id, agent_id, origin_kind, origin) VALUES (?, ?, 777001, 'routine', 'routine-run:1') RETURNING id`, w.one, w.alice)
	callers := map[string]Caller{
		"another member in the owner's conversation": w.chatOf(w.bob, w.aliceConv),
		"the owner in another workspace":             {Workspace: w.two, User: w.alice, Conversation: w.aliceConv, Chat: true},
		"a routine's conversation":                   w.chatOf(w.alice, routine),
		"a call not made by the sidecar":             {Workspace: w.one, User: w.alice, Conversation: w.aliceConv},
		"a CLI turn":                                 {Workspace: w.one, User: w.alice, Conversation: w.aliceConv, Chat: true, CLI: true},
	}
	for name, caller := range callers {
		refused := refusalOf(t, w.invoke(caller, "create_board", args))
		if refused.Code != apierr.CodeAgentApprovalUnavailable {
			t.Fatalf("%s = %d %s", name, refused.Status, refused.Code)
		}
	}
	if ran.Load() != 0 || w.rows("allowed") != 1 || w.rows("") != 1 {
		t.Fatalf("a caller who is not the owner's chat ran %d calls or touched the row: %d rows", ran.Load(), w.rows(""))
	}
	if got := w.counter(w.alice, "approval_allowed"); got != 0 {
		t.Fatalf("%d allowed events", got)
	}

	if err := w.approvals.Answer(context.Background(), w.one, w.bob, w.aliceConv, id, false); !errors.Is(err, toolapproval.ErrNotFound) {
		t.Fatalf("another member answering the owner's question: %v", err)
	}
	if err := w.approvals.Answer(context.Background(), w.two, w.alice, w.aliceConv, id, false); !errors.Is(err, toolapproval.ErrNotFound) {
		t.Fatalf("another workspace answering the owner's question: %v", err)
	}

	bobsOwn := w.asked(w.chatOf(w.bob, w.bobConv), "create_board", args)
	if bobsOwn == id || w.rows("allowed") != 1 {
		t.Fatal("another member's conversation saw the owner's row")
	}
	policytest.PutApprovals(t, w.policy(), w.two, w.alice, nil, nil, "owner_may")
	if err := w.invoke(Caller{Workspace: w.two, User: w.alice, Conversation: w.aliceConv2, Chat: true}, "create_board", args); err != nil {
		t.Fatalf("a workspace that never required approval was asked: %v", err)
	}
	if err := w.invoke(w.aliceChat(), "create_board", args); err != nil {
		t.Fatalf("the owner's own chat: %v", err)
	}
	if ran.Load() != 2 {
		t.Fatalf("%d calls ran", ran.Load())
	}
}

func TestACallTheChecksWouldRefuseIsNeverAsked(t *testing.T) {
	t.Run("a space the policy denies", func(t *testing.T) {
		w := newWorld(t)
		w.require("write")
		ran := w.counting("create_board")
		policytest.PutDeniedSpaces(t, w.db, w.policy(), w.one, w.alice, w.shared)
		refusedCoded(t, w.invoke(w.aliceChat(), "create_board", w.boardArgs("Denied")), http.StatusForbidden, apierr.CodeAgentSpaceDenied)
		w.nothingAsked(ran)
	})
	t.Run("a space of someone else", func(t *testing.T) {
		w := newWorld(t)
		w.require("write")
		ran := w.counting("create_board")
		args, _ := json.Marshal(map[string]any{"space_id": w.bobPrivate, "name": "Theirs"})
		refusedCoded(t, w.invoke(w.aliceChat(), "create_board", args), http.StatusNotFound, "")
		w.nothingAsked(ran)
	})
	t.Run("a space that does not exist", func(t *testing.T) {
		w := newWorld(t)
		w.require("write")
		ran := w.counting("create_board")
		args, _ := json.Marshal(map[string]any{"space_id": 987654, "name": "Nowhere"})
		refusedCoded(t, w.invoke(w.aliceChat(), "create_board", args), http.StatusNotFound, "")
		w.nothingAsked(ran)
	})
	t.Run("a space of another workspace", func(t *testing.T) {
		w := newWorld(t)
		w.require("write")
		ran := w.counting("create_board")
		args, _ := json.Marshal(map[string]any{"space_id": w.alicePrivate2, "name": "Elsewhere"})
		refusedCoded(t, w.invoke(w.aliceChat(), "create_board", args), http.StatusNotFound, "")
		w.nothingAsked(ran)
	})
	t.Run("the personal browser in a conversation that is not private", func(t *testing.T) {
		w := newWorld(t)
		w.require("browser")
		ran := w.counting("browser_open")
		w.exec(`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'viewer')`, w.aliceConv, w.bob)
		refusedCoded(t, w.invoke(w.aliceChat(), "browser_open", []byte(`{"url":"https://example.com"}`)), http.StatusForbidden, apierr.CodeConversationBrowserPrivate)
		w.nothingAsked(ran)
	})
	t.Run("the same calls are asked when nothing refuses them", func(t *testing.T) {
		w := newWorld(t)
		w.require("write", "browser")
		w.counting("create_board")
		w.counting("browser_open")
		w.asked(w.aliceChat(), "create_board", w.boardArgs("Fine"))
		w.asked(w.aliceChat(), "browser_open", []byte(`{"url":"https://example.com"}`))
	})
}

func (w *world) nothingAsked(ran *atomic.Int64) {
	w.t.Helper()
	if w.rows("") != 0 || ran.Load() != 0 || w.counter(w.alice, "approval_asked") != 0 {
		w.t.Fatalf("a refused call wrote %d rows, ran %d times and counted %d questions", w.rows(""), ran.Load(), w.counter(w.alice, "approval_asked"))
	}
}

type answeringStore struct {
	approvalStore
	between func()
}

func (a answeringStore) Ask(ctx context.Context, c toolapproval.Call) (toolapproval.Question, error) {
	a.between()
	return a.approvalStore.Ask(ctx, c)
}

func TestAnAnswerBetweenTheClaimAndTheAskStillRunsTheCall(t *testing.T) {
	w := newWorld(t)
	w.require("write")
	ran := w.counting("create_board")
	args := w.boardArgs("Raced")
	w.asked(w.aliceChat(), "create_board", args)
	w.tools.approvals = answeringStore{approvalStore: w.approvals, between: func() {
		w.exec(`UPDATE agent_tool_approvals SET state = 'allowed', answered_at = created_at WHERE state = 'pending'`)
	}}
	if err := w.invoke(w.aliceChat(), "create_board", args); err != nil {
		t.Fatalf("a call answered while it was being asked: %v", err)
	}
	if ran.Load() != 1 || w.rows("used") != 1 {
		t.Fatalf("%d ran, %d used", ran.Load(), w.rows("used"))
	}
}

func TestKeysThatDifferOnlyInCaseAreRefusedBeforeAnyQuestion(t *testing.T) {
	w := newWorld(t)
	w.require("write")
	ran := w.counting("create_board")
	args := json.RawMessage(fmt.Sprintf(`{"space_id":%d,"SPACE_ID":%d,"name":"Twice"}`, w.shared, w.bobPrivate))
	for range 10 {
		refusedCoded(t, w.invoke(w.aliceChat(), "create_board", args), http.StatusForbidden, apierr.CodeAgentApprovalUnavailable)
	}
	if w.rows("") != 0 || ran.Load() != 0 {
		t.Fatalf("%d rows, %d ran", w.rows(""), ran.Load())
	}
}
