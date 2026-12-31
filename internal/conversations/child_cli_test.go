package conversations

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/unattended"
)

func (f *childEnv) kind() unattended.Kind { return f.svc.ChildTurns() }

func (f *childEnv) find(chat int64, inputs ...int64) (unattended.Work, bool) {
	f.t.Helper()
	tx, err := f.db.BeginTx(f.t.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	w, found, err := f.kind().Find(f.t.Context(), tx, chat, inputs)
	if err != nil {
		f.t.Fatal(err)
	}
	return w, found
}

func (f *childEnv) codingWork(id int64) unattended.Work {
	f.t.Helper()
	w, found := f.find(f.childChat(id).ID)
	if !found {
		f.t.Fatal("the child's turn wasn't found")
	}
	w.Kind = f.kind().Name()
	return w
}

func (f *childEnv) refusal(w unattended.Work) string {
	f.t.Helper()
	tx, err := f.db.BeginTx(f.t.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	err = f.kind().Allowed(f.t.Context(), tx, w)
	if err == nil {
		return ""
	}
	refused, ok := unattended.AsRefusal(err)
	if !ok {
		f.t.Fatalf("allowed = %v", err)
	}
	return refused.Reason
}

func (f *childEnv) inTx(do func(tx *sql.Tx) error) {
	f.t.Helper()
	tx, err := f.db.Begin()
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := do(tx); err != nil {
		f.t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		f.t.Fatal(err)
	}
}

func (f *childEnv) ended(turn string, out unattended.Outcome) {
	f.t.Helper()
	f.inTx(func(tx *sql.Tx) error {
		_, err := unattended.Finish(f.t.Context(), tx, f.kind(), turn, out, time.Now())
		return err
	})
}

func (f *childEnv) owed(turn string) string {
	f.t.Helper()
	r, found, err := unattended.ByTurn(f.t.Context(), f.db, turn)
	if err != nil || !found {
		f.t.Fatalf("turn %s = %v, %v", turn, found, err)
	}
	return r.StopReason
}

func (f *childEnv) status(id int64) ChildStatus {
	f.t.Helper()
	family, err := f.svc.Children(f.t.Context(), f.p, []int64{id})
	if err != nil {
		f.t.Fatal(err)
	}
	return family.Children[0]
}

func (f *childEnv) launchedAndEnded(id int64) {
	f.t.Helper()
	turn := fmt.Sprintf("c1-of-%d", id)
	f.claim(id, turn)
	f.ended(turn, unattended.Outcome{Known: true, Launched: true, Status: "ok"})
}

func (f *childEnv) claim(id int64, turn string) {
	f.t.Helper()
	w := f.codingWork(id)
	if why := f.refusal(w); why != "" {
		f.t.Fatalf("the turn is refused: %s", why)
	}
	f.inTx(func(tx *sql.Tx) error {
		_, _, err := unattended.Claim(f.t.Context(), tx, w, "", turn, "sent", time.Now())
		return err
	})
	if ok, err := unattended.Offer(f.t.Context(), f.db, turn, 1); err != nil || !ok {
		f.t.Fatalf("offer = %v, %v", ok, err)
	}
}

func TestACodingChildRunsOnTheChosenAccountAndAnswers(t *testing.T) {
	f := newCodingEnv(t)
	id := f.runningCodingChild(f.choose())
	agent := f.expect(id, "running")
	in := f.rt.inputs[agent]
	if len(in) != 1 || !in[0].Unattended || in[0].Capability != fmt.Sprintf("coding-%d-1", f.childChat(id).ID) || in[0].Skills != "" || len(in[0].OfferedTools) != 0 {
		t.Fatalf("sent %+v", in)
	}
	model, err := f.runtime.Model(t.Context(), agent)
	want := agentrt.ModelRef{Provider: "cli-claude", ModelID: "opus", Account: f.handle(f.owner.id)}
	if err != nil || model.ModelRef != want {
		t.Fatalf("runs on %+v, %v", model, err)
	}
	work := unattended.Work{Kind: "child", Item: fmt.Sprintf("%d:1", id), Workspace: f.p.Workspace, User: f.owner.id, Conversation: f.childChat(id).ID,
		CLI: "claude", Model: "opus", Account: want.Account, Login: int64(f.count("SELECT wait_login FROM cli_accounts"))}
	if got := f.codingWork(id); got != work {
		t.Fatalf("work %+v, want %+v", got, work)
	}
	if p, err := f.svc.ChildCLIPrincipal(t.Context(), work.Conversation, 1); err != nil || p != (Principal{Conversation: work.Conversation, AgentConversation: agent, Workspace: f.p.Workspace, User: f.owner.id}) {
		t.Fatalf("principal %+v, %v", p, err)
	}
	f.launchedAndEnded(id)
	f.finish(agent)
	f.tick()
	f.expect(id, "done")
	if c := f.status(id); c.Reply != "finished" || c.CLI != "claude" || c.Result != "" {
		t.Fatalf("status %+v", c)
	}
	if _, err := f.svc.ChildCLIPrincipal(t.Context(), f.childChat(id).ID, 1); !errors.Is(err, ErrInactive) {
		t.Fatalf("a finished child may run: %v", err)
	}
}

func TestOnlyTheTurnsOfACodingChildAreFound(t *testing.T) {
	f := newCodingEnv(t)
	d := f.choose()
	server := f.open("server")
	coding := f.runningCodingChild(d)
	chat := f.childChat(coding).ID
	for name, other := range map[string]int64{"a server model child": f.childChat(server).ID, "the parent": f.p.Conversation, "nothing": 99999} {
		if _, found := f.find(other, 1); found {
			t.Errorf("%s has a child's turn", name)
		}
		if _, err := f.svc.ChildCLIPrincipal(t.Context(), other, 1); !errors.Is(err, ErrInactive) {
			t.Errorf("%s = %v", name, err)
		}
	}
	if _, err := f.svc.ChildCLIPrincipal(t.Context(), chat, 2); !errors.Is(err, ErrInactive) {
		t.Errorf("another round = %v", err)
	}
	f.exec("UPDATE conversations SET origin_submission=NULL WHERE id=?", chat)
	if _, found := f.find(chat, 4242); !found {
		t.Error("a turn that came before its submission was recorded isn't found")
	}
	f.exec("UPDATE conversations SET origin_submission=4242 WHERE id=?", chat)
	f.exec("UPDATE conversation_children SET state='done' WHERE id=?", coding)
	if _, found := f.find(chat, 7); found {
		t.Error("the owner's later message counts as the child's turn")
	}
	w, found := f.find(chat, 7, 4242)
	if !found || f.refusal(w) == "" {
		t.Errorf("a round that is over = %+v, %v", w, found)
	}
}

func TestACodingChildReservesNoFolder(t *testing.T) {
	f := newCodingEnv(t)
	f.choose()
	r := f.codingRequest()
	r.Folder = "Launch"
	if _, err := f.svc.OpenChild(t.Context(), f.p, f.sub, r); !errors.Is(err, ErrChildCoding) {
		t.Fatal(err)
	}
}

func TestACodingChildCountsTowardTheLimits(t *testing.T) {
	f := newCodingEnv(t)
	f.choose()
	for i := range childCapacity {
		f.open(fmt.Sprint(i))
	}
	id, err := f.svc.OpenChild(t.Context(), f.p, f.sub, f.codingRequest())
	if err != nil {
		t.Fatal(err)
	}
	f.tick()
	f.expect(id, "queued")
	f.exec("UPDATE conversation_children SET state='done' WHERE id<>?", id)
	f.tick()
	f.expect(id, "running")
}

func TestARoundHasOneCodingTurn(t *testing.T) {
	f := newCodingEnv(t)
	id := f.runningCodingChild(f.choose())
	first := f.codingWork(id)
	f.claim(id, "c1-first")
	f.inTx(func(tx *sql.Tx) error {
		if _, _, err := unattended.Claim(t.Context(), tx, first, "", "c1-second", "sent", time.Now()); !errors.Is(err, unattended.ErrUsed) {
			t.Errorf("a second turn = %v", err)
		}
		return nil
	})
	f.finish(f.expect(id, "running"))
	f.ended("c1-first", unattended.Outcome{Known: true, Launched: true, Status: "ok"})
	f.tick()
	if err := f.svc.ActOnChild(t.Context(), f.p, f.sub, "send", ChildAction{ID: id, Round: 1, Text: "more"}); err != nil {
		t.Fatal(err)
	}
	clear(f.runtime.status)
	f.tick()
	if why := f.refusal(first); why != unattended.ReasonNotAllowed {
		t.Fatalf("the first round may run in the second: %q", why)
	}
	elsewhere := f.codingWork(id)
	elsewhere.Conversation = f.p.Conversation
	if why := f.refusal(elsewhere); why != unattended.ReasonNotAllowed {
		t.Fatalf("the child's turn may run in another conversation: %q", why)
	}
	if next := f.codingWork(id); next.Item == first.Item {
		t.Fatalf("both rounds are %q", next.Item)
	}
	f.claim(id, "c1-next")
}

func TestAStopIsOwedAtOnceAndCountsOnceTheWorkerConfirmsIt(t *testing.T) {
	yes := true
	for name, c := range map[string]struct {
		stop         func(f *childEnv, id, delegation int64)
		owed, result string
	}{
		"parent stopped": {func(f *childEnv, _, _ int64) { f.stop() }, "stopped", ""},
		"this child stopped": {func(f *childEnv, id, _ int64) {
			if err := f.svc.ActOnChild(f.t.Context(), f.p, f.sub, "stop", ChildAction{ID: id, Round: 1}); err != nil {
				f.t.Fatal(err)
			}
		}, "stopped", ""},
		"account taken back": {func(f *childEnv, _, d int64) { f.withdraw(204, d) }, "stopped", ""},
		"parent shared": {func(f *childEnv, _, _ int64) {
			f.exec("INSERT INTO conversation_members (conversation_id,user_id,role) SELECT ?,id,'viewer' FROM users WHERE id<>?", f.p.Conversation, f.owner.id)
		}, "not_allowed", "not_allowed"},
		"space left": {func(f *childEnv, _, _ int64) { f.exec("DELETE FROM space_members WHERE space_id=?", f.space) }, "space_lost", "space_lost"},
		"space viewer": {func(f *childEnv, _, _ int64) {
			f.exec("UPDATE space_members SET role='viewer' WHERE user_id=?", f.owner.id)
		}, "space_lost", "space_lost"},
		"policy": {func(f *childEnv, _, _ int64) {
			f.setPolicy(f.p.Workspace, f.owner.id, agentpolicy.Update{DenyPersonalCLILogins: &yes})
			f.tick()
		}, "not_allowed", "not_allowed"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCodingEnv(t)
			f.invite(f.owner, f.p.Workspace, "reader@example.com")
			f.sharedSpace()
			d := f.choose()
			id := f.runningCodingChild(d)
			work := f.codingWork(id)
			f.claim(id, "c1-turn")
			c.stop(f, id, d)
			if got := f.owed("c1-turn"); got != c.owed {
				t.Fatalf("the stop that is owed = %q", got)
			}
			if f.refusal(work) == "" {
				t.Fatal("a stopped child may still run")
			}
			for range 7 {
				f.tick()
				f.expect(id, "stopping")
			}
			f.ended("c1-turn", unattended.Outcome{Known: true, Launched: true, Status: "stopped"})
			f.tick()
			agent := f.expect(id, "stopped")
			if f.count("SELECT count(*) FROM conversation_children WHERE result<>'"+c.result+"' OR reply<>''") != 0 || len(f.rt.targeted[agent]) == 0 {
				t.Fatal("the child's end isn't told")
			}
		})
	}
}

func TestTheStopOfADeletedChildIsKeptUntilTheWorkerConfirmsIt(t *testing.T) {
	for name, which := range map[string]func(f *childEnv, id int64) int64{
		"the child":  func(f *childEnv, id int64) int64 { return f.childChat(id).ID },
		"the parent": func(f *childEnv, _ int64) int64 { return f.p.Conversation },
	} {
		t.Run(name, func(t *testing.T) {
			f := newCodingEnv(t)
			id := f.runningCodingChild(f.choose())
			f.claim(id, "c1-turn")
			f.exec("DELETE FROM conversations WHERE id=?", which(f, id))
			if got := f.owed("c1-turn"); got != unattended.ReasonNotAllowed {
				t.Fatalf("the stop that is owed = %q", got)
			}
			for range 7 {
				f.tick()
				if f.count("SELECT count(*) FROM conversation_child_aborts") != 1 {
					t.Fatal("the owed stop was forgotten")
				}
			}
			f.ended("c1-turn", unattended.Outcome{Known: true, Launched: true})
			f.tick()
			if f.count("SELECT count(*) FROM conversation_child_aborts") != 0 {
				t.Fatal("the confirmed stop is still owed")
			}
		})
	}
}

func TestAFailedTurnThatStillRunsKeepsItsReason(t *testing.T) {
	f := newCodingEnv(t)
	id := f.runningCodingChild(f.choose())
	f.claim(id, "c1-turn")
	f.runtime.outcome = string(TurnLimit)
	f.finish(f.expect(id, "running"))
	for range 7 {
		f.tick()
		f.expect(id, "running")
	}
	f.stop()
	f.ended("c1-turn", unattended.Outcome{Known: true, Launched: true, Status: "failed"})
	f.tick()
	f.expect(id, "failed")
	if c := f.status(id); c.Result != string(TurnLimit) {
		t.Fatalf("status %+v", c)
	}
}

func TestAnAnswerWithNoLaunchOfTheCodingAgentIsNotKept(t *testing.T) {
	for name, claimed := range map[string]bool{"never claimed": false, "claimed and never launched": true} {
		t.Run(name, func(t *testing.T) {
			f := newCodingEnv(t)
			id := f.runningCodingChild(f.choose())
			if claimed {
				w := f.codingWork(id)
				f.inTx(func(tx *sql.Tx) error {
					_, _, err := unattended.Claim(t.Context(), tx, w, "", "c1-turn", "sent", time.Now())
					return err
				})
				f.ended("c1-turn", unattended.Outcome{Known: true, Status: "failed"})
			}
			f.finish(f.expect(id, "running"))
			f.tick()
			f.expect(id, "failed")
			if c := f.status(id); c.Reply != "" || c.Result != unattended.ReasonUnavailable {
				t.Fatalf("status %+v", c)
			}
		})
	}
}

type unreadModel struct{ *childRuntime }

func (unreadModel) Model(context.Context, int64) (agentrt.ModelState, error) {
	return agentrt.ModelState{}, errors.New("connection reset")
}

func TestARoundWaitsWhileTheModelOfItsChatCannotBeRead(t *testing.T) {
	f := newCodingEnv(t)
	f.choose()
	id, err := f.svc.OpenChild(t.Context(), f.p, f.sub, f.codingRequest())
	if err != nil {
		t.Fatal(err)
	}
	live := f.svc.agent
	f.svc.agent = func(context.Context) (Runtime, error) { return unreadModel{f.runtime}, nil }
	f.tick()
	if agent := f.expect(id, "starting"); len(f.rt.inputs[agent]) != 0 {
		t.Fatalf("sent %+v", f.rt.inputs[agent])
	}
	f.svc.agent = live
	f.clock.advance(time.Hour)
	f.tick()
	if agent := f.expect(id, "running"); len(f.rt.inputs[agent]) != 1 {
		t.Fatalf("sent %+v", f.rt.inputs[agent])
	}
}

func TestAnAnswerIsNotKeptWhenItsTurnWasToBeStopped(t *testing.T) {
	f := newCodingEnv(t)
	id := f.runningCodingChild(f.choose())
	f.claim(id, "c1-turn")
	f.inTx(func(tx *sql.Tx) error {
		return unattended.StopTurn(t.Context(), tx, "c1-turn", unattended.ReasonNotAllowed)
	})
	f.finish(f.expect(id, "running"))
	f.ended("c1-turn", unattended.Outcome{Known: true, Launched: true, Status: "ok"})
	f.tick()
	f.expect(id, "stopped")
	if c := f.status(id); c.Reply != "" || c.Result != unattended.ReasonNotAllowed {
		t.Fatalf("status %+v", c)
	}
}

func TestEveryReasonOfATurnHasAWordOnTheChild(t *testing.T) {
	for end, want := range map[unattended.End]string{
		{Reason: unattended.ReasonLoginRequired}:                                  "login_required",
		{Status: "login_required"}:                                                "login_required",
		{Reason: unattended.ReasonLimited}:                                        "limit",
		{Reason: unattended.ReasonBudget}:                                         "budget",
		{Reason: unattended.ReasonUnavailable}:                                    "unavailable",
		{Reason: unattended.ReasonUnavailable, MayHaveRun: true, Confirmed: true}: "effects_unknown",
		{MayHaveRun: true}:                                                        "effects_unknown",
		{Reason: unattended.ReasonStopped, MayHaveRun: true}:                      "effects_unknown",
		{Reason: unattended.ReasonLoginRequired, MayHaveRun: true}:                "effects_unknown",
		{Reason: unattended.ReasonUnknown}:                                        "effects_unknown",
		{Reason: unattended.ReasonSpaceLost}:                                      "space_lost",
		{Reason: unattended.ReasonOutdated}:                                       "worker_outdated",
		{Reason: unattended.ReasonNotAllowed}:                                     "not_allowed",
		{Reason: string(agentpolicy.ReasonPersonalCLI)}:                           "not_allowed",
		{Reason: unattended.ReasonStopped, MayHaveRun: true, Confirmed: true}:     "",
		{Status: "ok", MayHaveRun: true, Confirmed: true}:                         "",
		{Status: "failed", MayHaveRun: true, Confirmed: true}:                     "",
	} {
		f := newCodingEnv(t)
		id := f.runningCodingChild(f.choose())
		f.inTx(func(tx *sql.Tx) error { return f.kind().Ended(t.Context(), tx, f.codingWorkIn(tx, id), end) })
		if got := f.status(id).Result; got != want {
			t.Errorf("%+v = %q, want %q", end, got, want)
		}
	}
}

func (f *childEnv) codingWorkIn(tx *sql.Tx, id int64) unattended.Work {
	f.t.Helper()
	var chat int64
	if err := tx.QueryRow("SELECT id FROM conversations WHERE origin='child:'||?", id).Scan(&chat); err != nil {
		f.t.Fatal(err)
	}
	w, _, err := f.kind().Find(f.t.Context(), tx, chat, nil)
	if err != nil {
		f.t.Fatal(err)
	}
	return w
}

func TestARestoreEndsEveryCodingChildThatWasNotOver(t *testing.T) {
	f := newCodingEnv(t)
	d := f.choose()
	claimed := f.runningCodingChild(d)
	f.claim(claimed, "c1-turn")
	later := f.codingRequest()
	later.Key = "later"
	unclaimed, err := f.svc.OpenChild(t.Context(), f.p, f.sub, later)
	if err != nil {
		t.Fatal(err)
	}
	server := f.open("server")
	f.inTx(func(tx *sql.Tx) error { return EndRestoredChildren(t.Context(), tx) })
	for _, id := range []int64{claimed, unclaimed} {
		f.expect(id, "failed")
		if c := f.status(id); c.Result != unattended.ReasonUnknown {
			t.Errorf("status %+v", c)
		}
	}
	f.expect(server, "queued")
	r := f.codingRequest()
	r.Key = "again"
	if _, err := f.svc.OpenChild(t.Context(), f.p, f.sub, r); !errors.Is(err, ErrChildAccount) {
		t.Errorf("a choice from before the restore = %v", err)
	}
	f.exec("DROP TRIGGER child_turn_stops")
	f.exec("CREATE TABLE old_children AS SELECT * FROM conversation_children")
	f.inTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec("DROP TABLE conversation_children"); err != nil {
			return err
		}
		return EndRestoredChildren(t.Context(), tx)
	})
}

func TestARestoreEndsTheCodingChildrenOfARoutinesConversation(t *testing.T) {
	f := newCodingEnv(t)
	d := f.choose()
	running := f.runningCodingChild(d)
	f.claim(running, "c1-turn")
	r := f.codingRequest()
	r.Key = "waits"
	r.DependsOn = []int64{running}
	waiting, err := f.svc.OpenChild(t.Context(), f.p, f.sub, r)
	if err != nil {
		t.Fatal(err)
	}
	f.exec("DROP TRIGGER conversations_fixed_identity")
	f.exec("UPDATE conversations SET origin='routine-run:1', origin_kind='routine' WHERE id=?", f.p.Conversation)
	f.inTx(func(tx *sql.Tx) error { return EndRestoredChildren(t.Context(), tx) })
	f.tick()
	for _, id := range []int64{running, waiting} {
		f.expect(id, "failed")
	}
}

func TestAnExpiredLoginIsWhyTheChildFailed(t *testing.T) {
	const expired = "UPDATE cli_accounts SET state='reconnect'"
	for name, c := range map[string]struct {
		change        []string
		state, result string
	}{
		"expired":                  {[]string{expired}, "failed", "login_required"},
		"signed in again":          {[]string{"UPDATE cli_accounts SET wait_login=wait_login+1"}, "failed", "login_required"},
		"signed out":               {[]string{"DELETE FROM cli_accounts"}, "failed", "login_required"},
		"taken back, then expired": {[]string{"UPDATE conversation_delegations SET account_ended='owner'", expired}, "stopped", ""},
		"stopped, then expired":    {[]string{"UPDATE conversation_children SET state='stopping'", expired}, "stopped", ""},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCodingEnv(t)
			id := f.runningCodingChild(f.choose())
			f.claim(id, "c1-turn")
			for _, change := range c.change {
				f.exec(change)
			}
			f.expect(id, "stopping")
			f.ended("c1-turn", unattended.Outcome{Known: true, Launched: true, Status: "stopped"})
			f.tick()
			f.expect(id, c.state)
			if got := f.status(id); got.Result != c.result || got.Reply != "" {
				t.Fatalf("status %+v", got)
			}
		})
	}
}

func TestAFailedCodingTurnIsToldApartFromAnAnswer(t *testing.T) {
	for _, result := range []TurnResult{TurnFailed, TurnLoginRequired, TurnLimit, TurnApprovalExpired, TurnEffectsUnknown} {
		t.Run(string(result), func(t *testing.T) {
			f := newCodingEnv(t)
			id := f.runningCodingChild(f.choose())
			f.claim(id, "c1-turn")
			agent := f.expect(id, "running")
			f.runtime.outcome = string(result)
			f.finish(agent)
			f.ended("c1-turn", unattended.Outcome{Known: true, Launched: true, Status: "failed"})
			f.tick()
			f.expect(id, "failed")
			want := string(result)
			if result == TurnFailed {
				want = ""
			}
			if c := f.status(id); c.Reply != "" || c.Result != want {
				t.Fatalf("status %+v", c)
			}
		})
	}
}

func TestAccessPrivacyAndTheChoiceAreCheckedUntilTheChildSettled(t *testing.T) {
	yes := true
	for name, lose := range map[string]func(f *childEnv, chat int64){
		"space access": func(f *childEnv, _ int64) {
			f.exec("DELETE FROM space_members WHERE space_id=?", f.space)
		},
		"the parent shared": func(f *childEnv, _ int64) {
			f.exec("DROP TRIGGER children_share")
			f.exec("DROP TRIGGER delegation_account_shared")
			f.exec("INSERT INTO conversation_members (conversation_id,user_id,role) SELECT ?,id,'viewer' FROM users WHERE id<>?", f.p.Conversation, f.owner.id)
		},
		"the child shared": func(f *childEnv, chat int64) {
			f.exec("DROP TRIGGER children_share")
			f.exec("INSERT INTO conversation_members (conversation_id,user_id,role) SELECT ?,id,'viewer' FROM users WHERE id<>?", chat, f.owner.id)
		},
		"the login": func(f *childEnv, _ int64) {
			f.exec("DROP TRIGGER delegation_account_replaced")
			f.exec("UPDATE cli_accounts SET wait_login=wait_login+1")
		},
		"the policy": func(f *childEnv, _ int64) {
			f.setPolicy(f.p.Workspace, f.owner.id, agentpolicy.Update{DenyPersonalCLILogins: &yes})
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCodingEnv(t)
			f.invite(f.owner, f.p.Workspace, "reader@example.com")
			f.sharedSpace()
			id := f.runningCodingChild(f.choose())
			agent, work := f.expect(id, "running"), f.codingWork(id)
			f.launchedAndEnded(id)
			f.finish(agent)
			f.runtime.afterStatus = func(sub int64) {
				if (sub-1000)%submissionStride == agent {
					f.runtime.afterStatus = nil
					lose(f, work.Conversation)
				}
			}
			f.tick()
			if f.expect(id, "stopping"); f.count("SELECT count(*) FROM conversation_children WHERE reply<>''") != 0 {
				t.Fatal("the reply was kept after the right to it ended")
			}
			if f.refusal(work) == "" {
				t.Fatal("it may still run")
			}
			f.tick()
			f.expect(id, "stopped")
		})
	}
}

func TestTheRightToRunEndsAtOnceWithoutTheScheduler(t *testing.T) {
	for name, c := range map[string]struct{ lose, reason string }{
		"space access":                         {"DELETE FROM space_members", "stopped"},
		"parent shared":                        {"INSERT INTO conversation_members (conversation_id,user_id,role) SELECT (SELECT parent_id FROM conversation_children),id,'viewer' FROM users ORDER BY id DESC LIMIT 1", "stopped"},
		"taken back":                           {"UPDATE conversation_delegations SET account_ended='owner'", "stopped"},
		"signed out":                           {"UPDATE cli_accounts SET state='reconnect'", "stopped"},
		"stopped":                              {"UPDATE conversation_children SET state='stopping'", "stopped"},
		"settled":                              {"UPDATE conversation_children SET state='done'", "not_allowed"},
		"next round":                           {"UPDATE conversation_children SET round=2", "not_allowed"},
		"waits for an answer":                  {"UPDATE conversation_children SET waiting=1", "not_allowed"},
		"the child deleted":                    {"DELETE FROM conversation_children", "not_allowed"},
		"space access, the trigger missing":    {"DROP TRIGGER children_leave_space; DELETE FROM space_members", "space_lost"},
		"parent shared, the triggers missing":  {"DROP TRIGGER children_share; DROP TRIGGER delegation_account_shared; INSERT INTO conversation_members (conversation_id,user_id,role) SELECT (SELECT parent_id FROM conversation_children),id,'viewer' FROM users ORDER BY id DESC LIMIT 1", "not_allowed"},
		"signed in again, the trigger missing": {"DROP TRIGGER delegation_account_replaced; UPDATE cli_accounts SET wait_login=wait_login+1", "not_allowed"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCodingEnv(t)
			f.invite(f.owner, f.p.Workspace, "reader@example.com")
			f.sharedSpace()
			id := f.runningCodingChild(f.choose())
			work := f.codingWork(id)
			if why := f.refusal(work); why != "" {
				t.Fatalf("refused before: %s", why)
			}
			f.exec(c.lose)
			if why := f.refusal(work); why != c.reason {
				t.Fatalf("refused = %q, want %q", why, c.reason)
			}
		})
	}
}

func TestThePolicyEndsTheRightToRunAtOnce(t *testing.T) {
	f := newCodingEnv(t)
	work := f.codingWork(f.runningCodingChild(f.choose()))
	f.setPolicy(f.p.Workspace, f.owner.id, agentpolicy.Update{DeniedClasses: &[]string{"external"}})
	if f.refusal(work) == "" {
		t.Fatal("the policy isn't asked")
	}
}

func TestTheChoiceIsCheckedAgainRightBeforeTheChildStarts(t *testing.T) {
	f := newCodingEnv(t)
	f.exec("DROP TRIGGER delegation_account_replaced")
	f.choose()
	id, err := f.svc.OpenChild(t.Context(), f.p, f.sub, f.codingRequest())
	if err != nil {
		t.Fatal(err)
	}
	agent := f.svc.agent
	f.svc.agent = func(ctx context.Context) (Runtime, error) {
		f.exec("UPDATE cli_accounts SET wait_login=wait_login+1 WHERE EXISTS (SELECT 1 FROM conversation_children WHERE state='starting')")
		return agent(ctx)
	}
	f.tick()
	f.tick()
	f.expect(id, "stopped")
	for agent, sent := range f.rt.inputs {
		if agent != f.p.AgentConversation && len(sent) != 0 {
			t.Fatalf("the child was started with a choice that had ended: %+v", sent)
		}
	}
}

func TestTheParentAgentCannotAnswerOrLoosenACodingChild(t *testing.T) {
	f := newCodingEnv(t)
	id := f.runningCodingChild(f.choose())
	if err := f.svc.ActOnChild(t.Context(), f.p, f.sub, "answer", ChildAction{ID: id, Round: 1, Text: "yes, allow it"}); !errors.Is(err, ErrChildRequest) {
		t.Fatalf("answer = %v", err)
	}
	chat := path(f.p.Workspace, fmt.Sprintf("/%d", f.childChat(id).ID))
	f.owner.expect(http.StatusConflict, "PATCH", chat, map[string]any{"cli_permissions": "allow_all"})
	if f.count("SELECT count(*) FROM conversations WHERE cli_permissions='allow_all'") != 0 {
		t.Fatal("a running child allows everything")
	}
}

func TestACodingChildOpenedBeforeTheSendReturnsWaitsForTheChoice(t *testing.T) {
	f := newCodingEnv(t)
	opened := make(chan error, 1)
	f.runtime.afterSend = func(sub int64) {
		f.runtime.afterSend = nil
		started := make(chan struct{})
		go func() {
			close(started)
			run, err := f.svc.CallingSubmission(t.Context(), f.p, []int64{sub})
			if err == nil {
				_, err = f.svc.OpenChild(t.Context(), f.p, run, f.codingRequest())
			}
			opened <- err
		}()
		<-started
		select {
		case err := <-opened:
			opened <- err
		case <-time.After(300 * time.Millisecond):
		}
	}
	f.choose()
	if err := <-opened; err != nil {
		t.Fatalf("the agent's first call = %v", err)
	}
}
