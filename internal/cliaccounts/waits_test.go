//go:build unix

package cliaccounts

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/conversations"
)

func TestWaitRechecksQueueUsageAndExplicitChoice(t *testing.T) {
	e, conv, _ := switchEnv(t, true)
	ctx := t.Context()
	now := time.Now()
	soon, later := now.Add(2*time.Hour), now.Add(5*time.Hour)
	record := func(cli cliworker.CLI, at time.Time) {
		if err := e.svc.recordLimits(ctx, e.pinOf(e.owner.id, cli), []cliworker.Limit{{Window: "plan", Status: "rejected", ResetsAt: &at}}); err != nil {
			t.Fatal(err)
		}
	}
	record(cliworker.Claude, later)
	record(cliworker.Codex, soon)
	source, ok, err := e.svc.load(ctx, e.owner.id, ref{cli: cliworker.Claude})
	if err != nil || !ok {
		t.Fatal(err)
	}
	p, err := conversations.PrincipalOf(ctx, e.db, conv)
	if err != nil {
		t.Fatal(err)
	}
	w := conversations.LimitWait{Principal: p, Source: source.selection(), Model: agentrt.ModelRef{Provider: "cli-claude", ModelID: "opus"}}
	plan := func(at time.Time) conversations.LimitPlan {
		v, err := e.svc.PlanLimit(ctx, &w, at)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if got := plan(now); !got.At.Equal(soon) {
		t.Fatalf("earliest reset %+v", got)
	}
	if got := plan(soon); got.Model.Provider != "cli-codex" || got.Model.ModelID != "default" || got.Account == "" {
		t.Fatalf("queue did not return %+v", got)
	}
	record(cliworker.Codex, later)
	if got := plan(soon); !got.At.Equal(later) {
		t.Fatalf("new usage ignored %+v", got)
	}
	record(cliworker.Codex, soon)
	w.Model.Account = w.Source
	if got := plan(soon); !got.At.Equal(later) {
		t.Fatalf("explicit choice switched %+v", got)
	}
	if got := plan(later); got.Account != w.Source || got.Model != w.Model {
		t.Fatalf("explicit choice lost %+v", got)
	}
	expect(t, e.owner.do(http.MethodDelete, base+"/claude", nil), http.StatusNoContent)
	e.owner.connect(cliworker.Claude)
	if got := plan(later); got.Account != "" {
		t.Fatalf("revoked account was replaced %+v", got)
	}
}

func TestWaitUsesOnlyRelevantWindowsAndOriginalObservation(t *testing.T) {
	now := time.Now().UTC()
	reset := now.Add(5 * time.Hour)
	recent := now.Add(-45 * time.Minute)
	c := choice{shared: &sharedRow{SharedAccount: SharedAccount{CLI: cliworker.Claude, Limits: []cliworker.Limit{
		{Window: "seven_day_opus", Status: "rejected", ResetsAt: &reset},
		{Window: "plan", Status: "rejected", ObservedAt: recent.Format(time.RFC3339Nano)},
	}}}}
	if _, at := c.waitReset(cliworker.Claude, "opus", now); !at.Equal(reset) {
		t.Fatal(at)
	}
	if _, at := c.waitReset(cliworker.Claude, "sonnet", now); !at.Equal(recent.Add(time.Hour)) {
		t.Fatal(at)
	}
	if limited, _ := c.waitReset(cliworker.Claude, "sonnet", now.Add(16*time.Minute)); limited {
		t.Fatal("renewed old limit")
	}
}

func TestLimitWaitDoesNotFollowANewLoginInTheSameSlot(t *testing.T) {
	e, conv, _ := switchEnv(t, false)
	ctx := t.Context()
	r, ok, err := e.svc.load(ctx, e.owner.id, ref{cli: cliworker.Claude})
	if !ok || err != nil {
		t.Fatal(err)
	}
	p, err := conversations.PrincipalOf(ctx, e.db, conv)
	if err != nil {
		t.Fatal(err)
	}
	w := conversations.LimitWait{Principal: p, Source: (choice{row: r}).waitKey(), Model: agentrt.ModelRef{Provider: "cli-claude", ModelID: "default", Account: r.selection()}}
	if err := e.svc.recordLimits(ctx, r.pin(), []cliworker.Limit{{Window: "plan", Status: "rejected"}}); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.setConnected(ctx, p.User, r.ref, r.authMethod); err != nil {
		t.Fatal(err)
	}
	plan, err := e.svc.PlanLimit(ctx, &w, time.Now().Add(2*time.Hour))
	if err != nil || plan.Account != "" {
		t.Fatalf("new login received the old wait %+v %v", plan, err)
	}
}

func TestProxyRefusesASharedKeyReplacedAfterTheTurnWasChecked(t *testing.T) {
	e := newTurnEnv(t)
	p := newProvider(t)
	a := e.owner.addShared(e.ws, cliworker.Claude, p.URL)
	conv := e.conversation(e.owner)
	checked, ok, err := e.svc.sharedAccount(t.Context(), e.ws, a.ID)
	if err != nil || !ok {
		t.Fatal(err)
	}
	token, err := e.svc.mintToken(proxyClaims{Account: a.ID, Revision: checked.waitLogin, User: e.owner.id, Identity: e.acct(e.owner.id).Identity, Workspace: e.ws, Conversation: conv, Turn: "c1-wait"})
	if err != nil {
		t.Fatal(err)
	}
	if res := proxyCall(t, e, token, "/cli-proxy/v1/messages"); res.StatusCode != http.StatusOK {
		t.Fatalf("the checked key: %d", res.StatusCode)
	}
	expect(t, e.owner.do(http.MethodPatch, sharedPath(e.ws)+"/"+itoa(a.ID), map[string]string{"api_key": "fake-replacement-key-for-the-tests"}), http.StatusOK)
	before := len(p.requests())
	if res := proxyCall(t, e, token, "/cli-proxy/v1/messages"); res.StatusCode != http.StatusForbidden {
		t.Fatalf("the replaced key: %d", res.StatusCode)
	}
	if len(p.requests()) != before {
		t.Fatal("the replacement key reached the provider")
	}
}

func (e *turnEnv) scheduledReply(conv int64, r row) turnBody {
	e.t.Helper()
	id := strings.Repeat("c", 32)
	now := time.Now().UnixMilli()
	if _, err := e.db.Exec(`INSERT INTO continue_attempts (id, conversation_id, after_entry, expect_revision, provider, model_id, admit_by, created_at, wait_count, wait_account)
		VALUES (?, ?, 1, ?, 'cli-claude', 'default', ?, ?, 1, ?)`, id, conv, startRevision, now+60000, now, (choice{row: r}).waitKey()); err != nil {
		e.t.Fatal(err)
	}
	e.owner.setSwitching(map[string]any{"wait_for_limit": true})
	return turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hi", Pinned: true, ResumeAttempt: id}
}

func TestAScheduledReplyDoesNotStartWhenItsOwnerLosesAccessBeforeTheWorker(t *testing.T) {
	for name, revoke := range map[string]string{
		"disabled":   `UPDATE users SET disabled_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now') WHERE id = ?`,
		"membership": `DELETE FROM memberships WHERE user_id = ?`,
		"shared":     `INSERT INTO conversation_members (conversation_id, user_id, role) SELECT c.id, ?, 'viewer' FROM conversations c`,
	} {
		for _, revoked := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, revoked %t", name, revoked), func(t *testing.T) {
				e := newTurnEnv(t)
				e.owner.connect(cliworker.Claude)
				conv := e.conversation(e.owner)
				r, ok, err := e.svc.load(t.Context(), e.owner.id, ref{cli: cliworker.Claude})
				if err != nil || !ok {
					t.Fatal(err)
				}
				body := e.scheduledReply(conv, r)
				if revoked {
					e.svc.beforeServerStart = func() {
						who := e.owner.id
						if name == "shared" {
							who = e.other.id
						}
						if _, err := e.db.Exec(revoke, who); err != nil {
							t.Error(err)
						}
					}
				}
				d := done(e.turn(conv, body))
				calls := clitest.Calls(t, e.dirs(e.owner.id).Config(cliworker.Claude))
				switch {
				case revoked && (d.Status != cliworker.StatusStopped || len(calls) != 0):
					t.Fatalf("the worker received a scheduled reply after the loss: %+v %+v", d, calls)
				case !revoked && (d.Status != cliworker.StatusOK || len(calls) != 1):
					t.Fatalf("the scheduled reply did not run: %+v %+v", d, calls)
				}
			})
		}
	}
}

func TestAScheduledReplyOnAComputerDoesNotStartWhenItsConversationIsSharedBeforeTheSend(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	r, ok, err := e.svc.load(t.Context(), e.owner.id, ref{cli: cliworker.Claude})
	if err != nil || !ok {
		t.Fatal(err)
	}
	body := e.scheduledReply(conv, r)
	e.svc.beforeNodeSend = func() {
		if _, err := e.db.Exec(`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'viewer')`, conv, e.other.id); err != nil {
			t.Error(err)
		}
	}
	e.turn(conv, body)
	if calls := clitest.Calls(t, n.dirs[cliworker.Claude].Config(cliworker.Claude)); len(calls) != 0 {
		t.Fatalf("the computer received a turn: %+v", calls)
	}
}
