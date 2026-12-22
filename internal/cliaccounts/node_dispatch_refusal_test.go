//go:build unix

package cliaccounts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/conversations"
)

type changingLink struct {
	*fakeLink
	mu     sync.Mutex
	before func()
}

func (l *changingLink) Remote(user, node int64) (*cliworker.Remote, error) {
	l.mu.Lock()
	change := l.before
	l.before = nil
	l.mu.Unlock()
	if change != nil {
		change()
	}
	return l.fakeLink.Remote(user, node)
}

func eachLossWithoutTriggers(t *testing.T, scenario clitest.Scenario, run func(t *testing.T, f *lossFixture, l loss)) {
	t.Helper()
	for _, l := range losses {
		t.Run(l.name, func(t *testing.T) {
			f := newLossFixture(t, scenario)
			f.dropTriggers(l.triggers...)
			run(t, f, l)
		})
	}
}

func TestNoEventsAreReadFromAComputerAfterALossWhileItsLinkIsResolved(t *testing.T) {
	eachLossWithoutTriggers(t, clitest.Scenario{}, func(t *testing.T, f *lossFixture, l loss) {
		id := fmtID(f.conv, "t1")
		f.e.openNodeTurn(f.e.owner.id, f.e.ws, f.conv, f.n.id, f.account, id)
		turn := f.e.svc.placed().mustTurn(t, f.e.owner.id, id)
		link := &changingLink{fakeLink: f.e.link(), before: func() { l.apply(f, true) }}
		f.e.svc.SetNodes(link)
		events, finished, err := turn.Wait(context.Background(), 0)
		if err != nil || !finished || len(events) != 1 || events[0].Status != cliworker.StatusFailed {
			t.Fatalf("events = %+v finished = %v err = %v", events, finished, err)
		}
		if got := f.n.paths(); len(got) != 0 {
			t.Fatalf("the computer was sent %v after the loss", got)
		}
		if kind := f.e.endKind(id); kind != "revoked" {
			t.Fatalf("the row ended as %q", kind)
		}
	})
}

func (c *computerTools) sibling() string {
	c.t.Helper()
	conv := c.conversation(c.owner)
	execution := fmtID(conv, "t1")
	p := conversations.Principal{User: c.owner.id, Workspace: c.ws, Conversation: conv}
	if _, err := c.svc.insertNodeTurn(context.Background(), p, choice{row: c.acct}, execution, "boot", ""); err != nil {
		c.t.Fatal(err)
	}
	return execution
}

func TestARefusedToolCallEndsThatExecutionAndLeavesTheOthersOpen(t *testing.T) {
	for _, l := range losses {
		for _, atRoute := range []bool{false, true} {
			name := l.name + ", at the tool call"
			if atRoute {
				name = l.name + ", at the route"
			}
			t.Run(name, func(t *testing.T) {
				c := newComputerTools(t)
				f := &lossFixture{e: c.turnEnv, n: c.n, account: c.acct, conv: c.conv}
				f.extras()
				sibling := c.sibling()
				f.dropTriggers(l.triggers...)
				admit := c.admit(c.token, c.n.id)
				l.apply(f, true)
				if atRoute {
					if _, err := c.svc.NodeTools(context.Background(), c.n.id, c.token); err == nil {
						t.Fatal("the token is still accepted at the route")
					}
				} else if w := c.post(admit, listSpacesCall()); ran(w) {
					t.Fatalf("a call after the loss ran: %s", w.Body)
				}
				if kind := c.endKind(c.execution); kind != "revoked" {
					t.Fatalf("the refused execution ended as %q", kind)
				}
				if kind := c.endKind(sibling); kind != "" {
					t.Fatalf("another execution ended as %q", kind)
				}
				if f.openRows() != 1 {
					t.Fatal("the refused execution still counts against the computer")
				}
			})
		}
	}
}

func TestAToolCallPastItsDeadlineEndsItsExecutionAsExpired(t *testing.T) {
	c := newComputerTools(t)
	admit := c.admit(c.token, c.n.id)
	clock := &testClock{t: time.Now().Add(cliworker.DefaultTurnTimeout + time.Minute)}
	c.svc.clock = clock.now
	if w := c.post(admit, listSpacesCall()); ran(w) {
		t.Fatalf("a call past the deadline ran: %s", w.Body)
	}
	if kind := c.endKind(c.execution); kind != "expired" {
		t.Fatalf("the execution ended as %q", kind)
	}
}

func TestListingQuestionsWritesNothingEvenPastTheDeadline(t *testing.T) {
	f := newLossFixture(t, clitest.Scenario{})
	id := fmtID(f.conv, "t1")
	f.e.openNodeTurn(f.e.owner.id, f.e.ws, f.conv, f.n.id, f.account, id)
	clock := &testClock{t: time.Now().Add(cliworker.DefaultTurnTimeout + time.Minute)}
	f.e.svc.clock = clock.now
	if qs, err := f.e.svc.Questions(context.Background(), f.e.owner.id, f.conv); err != nil || len(qs) != 0 {
		t.Fatalf("questions = %v, err = %v", qs, err)
	}
	if kind := f.e.endKind(id); kind != "" {
		t.Fatalf("listing questions ended the row as %q", kind)
	}
	if got := f.n.paths(); len(got) != 0 {
		t.Fatalf("the computer was sent %v", got)
	}
}

func TestAWriteCallFollowsThePermissionsOfItsOwnConversationOnly(t *testing.T) {
	for _, own := range []string{"allow_all", "ask"} {
		t.Run("the turn's conversation is "+own, func(t *testing.T) {
			c := newComputerTools(t)
			conv := c.conversation(c.owner)
			p := conversations.Principal{User: c.owner.id, Workspace: c.ws, Conversation: conv}
			row, err := c.svc.insertNodeTurn(context.Background(), p, choice{row: c.acct}, fmtID(conv, "t1"), "boot", "")
			if err != nil {
				t.Fatal(err)
			}
			token, err := c.svc.nodeToolsTokenFor(row, c.identity(c.owner.id))
			if err != nil {
				t.Fatal(err)
			}
			unrelated := "allow_all"
			if own == "allow_all" {
				unrelated = "ask"
			}
			c.exec(`UPDATE conversations SET cli_permissions = ? WHERE id = ?`, own, conv)
			c.exec(`UPDATE conversations SET cli_permissions = ? WHERE id = ?`, unrelated, c.conv)
			w := c.post(c.admit(token, c.n.id), c.writeCall("note.md"))
			if got := ran(w); got != (own == "allow_all") {
				t.Fatalf("a write with the turn's conversation on %q ran = %v: %s", own, got, w.Body)
			}
		})
	}
}

func TestAnOfflineComputerStillHasItsLostTurnEnded(t *testing.T) {
	eachLossWithoutTriggers(t, clitest.Scenario{}, func(t *testing.T, f *lossFixture, l loss) {
		id := fmtID(f.conv, "t1")
		f.e.openNodeTurn(f.e.owner.id, f.e.ws, f.conv, f.n.id, f.account, id)
		turn := f.e.svc.placed().mustTurn(t, f.e.owner.id, id)
		f.e.svc.SetNodes(&offlineLink{fakeNodes: fakeNodes{}})
		l.apply(f, true)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		events, finished, err := turn.Wait(ctx, 0)
		if err != nil || !finished || len(events) != 1 || events[0].Status != cliworker.StatusFailed {
			t.Fatalf("events = %+v finished = %v err = %v", events, finished, err)
		}
		if kind := f.e.endKind(id); kind != "revoked" {
			t.Fatalf("the row ended as %q", kind)
		}
	})
}

func TestASignedTokenAtItsDeadlineEndsItsExecutionAtTheRouteAndNoOther(t *testing.T) {
	c := newComputerTools(t)
	sibling := c.sibling()
	clock := &testClock{t: time.UnixMilli(c.row.deadlineAt)}
	c.svc.clock = clock.now
	if _, err := c.svc.NodeTools(context.Background(), c.n.id, c.token); err == nil {
		t.Fatal("a token at its deadline is accepted")
	}
	if kind := c.endKind(c.execution); kind != "expired" {
		t.Fatalf("the execution ended as %q", kind)
	}
	if kind := c.endKind(sibling); kind != "" {
		t.Fatalf("another execution ended as %q", kind)
	}
}

func TestAnApprovalsClaimCreationAndPollStandOnTheDispatchStatement(t *testing.T) {
	for _, l := range losses {
		if len(l.triggers) == 0 {
			continue
		}
		t.Run(l.name, func(t *testing.T) {
			c := newComputerTools(t)
			f := &lossFixture{e: c.turnEnv, n: c.n, account: c.acct, conv: c.conv}
			f.extras()
			admit := c.admit(c.token, c.n.id)
			allowed := c.allowed(admit, c.writeCall("kept.md"))
			f.dropTriggers(l.triggers...)
			c.exec(`DROP TRIGGER node_tool_approvals_turn_ended`)
			l.apply(f, true)
			claims := nodeToolsClaims{Node: c.n.id, Execution: c.execution, User: c.owner.id, Workspace: c.ws, Conversation: c.conv,
				Identity: c.identity(c.owner.id), Nonce: c.row.nonce, Deadline: c.row.deadlineAt}
			kept := json.RawMessage(`{"content":"# From the computer\n","path":"kept.md","space_id":` + fmt.Sprint(c.space) + `}`)
			fresh := json.RawMessage(`{"content":"# From the computer\n","path":"fresh.md","space_id":` + fmt.Sprint(c.space) + `}`)
			keptTargets, err := approvalTargets(context.Background(), c.db, kept)
			if err != nil {
				t.Fatal(err)
			}
			freshTargets, err := approvalTargets(context.Background(), c.db, fresh)
			if err != nil {
				t.Fatal(err)
			}
			now := c.svc.clock().UnixMilli()
			tx, err := c.db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			if err := claimApproval(context.Background(), tx, claims, allowed, "write_doc", approvalHash("write_doc", kept), keptTargets, now); !errors.Is(err, errApprovalNotValid) {
				t.Fatalf("an approval was claimed after the loss: %v", err)
			}
			object, _ := argumentObject(fresh)
			if _, err := askApproval(context.Background(), tx, claims, "write_doc", approvalHash("write_doc", fresh), freshTargets, object, now); !errors.Is(err, errApprovalBusy) {
				t.Fatalf("a question was created after the loss: %v", err)
			}
			if err := tx.Rollback(); err != nil {
				t.Fatal(err)
			}
			if state, err := c.svc.NodeApproval(context.Background(), c.n.id, c.token, allowed); err == nil {
				t.Fatalf("the poll answered %q after the loss", state)
			}
		})
	}
}

func TestAnApprovedWriteRefusedAtTheDeadlineEndsItsExecutionAndNoOther(t *testing.T) {
	c := newComputerTools(t)
	sibling := c.sibling()
	admit := c.admit(c.token, c.n.id)
	call := c.writeCall("kept.md")
	approval := c.allowed(admit, call)
	clock := &testClock{t: time.UnixMilli(c.row.deadlineAt)}
	c.svc.clock = clock.now
	if c.runWith(admit, call, approval) {
		t.Fatal("an approved write ran at the deadline")
	}
	if kind := c.endKind(c.execution); kind != "expired" {
		t.Fatalf("the execution ended as %q", kind)
	}
	if kind := c.endKind(sibling); kind != "" {
		t.Fatalf("another execution ended as %q", kind)
	}
}
