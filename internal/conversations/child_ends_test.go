package conversations

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/unattended"
)

func (f *childEnv) stopChat(chat int64) {
	f.t.Helper()
	f.owner.expect(http.StatusNoContent, http.MethodPost, path(f.p.Workspace, fmt.Sprintf("/%d/stop", chat)), map[string]any{})
}

func (f *childEnv) whenRead(agent int64, then func()) {
	f.runtime.afterStatus = func(sub int64) {
		if (sub-1000)%submissionStride == agent {
			f.runtime.afterStatus = nil
			then()
		}
	}
}

func TestTheOwnersStopInTheChildItselfOwesTheStopOfItsTurn(t *testing.T) {
	f := newCodingEnv(t)
	id := f.runningCodingChild(f.choose())
	agent, work := f.expect(id, "running"), f.codingWork(id)
	f.claim(id, "c1-turn")
	f.stopChat(work.Conversation)
	if f.expect(id, "stopping"); f.owed("c1-turn") != unattended.ReasonStopped {
		t.Fatalf("owed = %q", f.owed("c1-turn"))
	}
	if why := f.refusal(work); why != unattended.ReasonStopped {
		t.Fatalf("refused = %q", why)
	}
	f.finish(agent)
	f.tick()
	f.expect(id, "stopping")
	f.ended("c1-turn", unattended.Outcome{Known: true, Launched: true, Status: "stopped"})
	f.tick()
	f.expect(id, "stopped")
	if c := f.status(id); c.Reply != "" {
		t.Fatalf("status %+v", c)
	}
}

func TestTheOwnersStopInOneChildLeavesTheOthers(t *testing.T) {
	f := newChildEnv(t)
	a, b := f.queue("a"), f.queue("b")
	f.tick()
	f.stopChat(f.childChat(a).ID)
	f.expect(a, "stopping")
	f.expect(b, "running")
	f.exec("UPDATE conversation_children SET state='done' WHERE id=?", b)
	f.stopChat(f.childChat(b).ID)
	f.expect(b, "done")
}

func TestTheTextOfADeletedChildIsWithheldFromItsParent(t *testing.T) {
	for name, coding := range map[string]bool{"a coding agent's": true, "a server model's": false} {
		t.Run(name, func(t *testing.T) {
			f := newCodingEnv(t)
			d := f.choose()
			var id int64
			if coding {
				id = f.runningCodingChild(d)
				f.launchedAndEnded(id)
			} else {
				id = f.open("server")
				f.tick()
			}
			f.finish(f.expect(id, "running"))
			f.tick()
			f.expect(id, "done")
			f.exec("UPDATE conversation_delegations SET closed=1, joined=1")
			f.exec("INSERT INTO conversation_child_files (child,path) VALUES (?,'a.md')", id)
			chat := f.childChat(id).ID
			f.setOwnerOnly(chat)
			f.owner.expect(http.StatusNoContent, http.MethodPost, trashPath(f.p.Workspace, chat)+"/trash", map[string]any{})
			live := f.svc.agent
			f.svc.agent = func(context.Context) (Runtime, error) { return &trashRuntime{fakeRuntime: f.rt}, nil }
			if err := f.svc.sweepTrash(t.Context(), time.Now().Add(2*trashWindow)); err != nil || f.count("SELECT count(*) FROM conversations WHERE origin_kind='child'") != 0 {
				t.Fatalf("the child wasn't purged: %v", err)
			}
			f.svc.agent = live
			family, err := f.svc.Children(t.Context(), f.p, []int64{id})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.svc.ReceiveChildren(t.Context(), f.p, family); err != nil {
				t.Fatal(err)
			}
			if c := family.Children[0]; c.State != "gone" || c.carriesText() {
				t.Errorf("the parent agent got %+v", c)
			}
			if c := f.family().Children[0]; c.State != "done" || c.carriesText() {
				t.Errorf("the list has %+v", c)
			}
			if got := f.marks(f.p.Conversation); got != noMarks {
				t.Errorf("the parent: %s", got)
			}
		})
	}
}

func TestAChildThatHasNotStartedIsNotGone(t *testing.T) {
	f := newChildEnv(t)
	if c := f.status(f.queue("a")); c.State != "queued" {
		t.Fatalf("status %+v", c)
	}
}

func TestTrashingTheParentEndsItsChildrenForGood(t *testing.T) {
	f := newCodingEnv(t)
	d := f.choose()
	id := f.runningCodingChild(d)
	server := f.open("server")
	agent, work := f.expect(id, "running"), f.codingWork(id)
	f.claim(id, "c1-turn")
	f.runtime.status[f.p.AgentConversation] = "done"
	parent := trashPath(f.p.Workspace, f.p.Conversation)
	f.owner.expect(http.StatusNoContent, http.MethodPost, parent+"/trash", map[string]any{})
	f.expect(id, "stopping")
	f.expect(server, "stopping")
	if f.owed("c1-turn") == "" {
		t.Fatal("no stop is owed")
	}
	f.owner.expect(http.StatusNoContent, http.MethodPost, parent+"/restore", map[string]any{})
	if f.refusal(work) == "" {
		t.Fatal("taking the parent back lets the child run")
	}
	if n := f.count("SELECT count(*) FROM conversation_delegations WHERE closed=0"); n != 0 {
		t.Fatalf("%d messages may still open children", n)
	}
	f.finish(agent)
	f.tick()
	f.expect(id, "stopping")
	f.ended("c1-turn", unattended.Outcome{Known: true, Launched: true, Status: "stopped"})
	f.tick()
	f.expect(id, "stopped")
	if c := f.status(id); c.Reply != "" {
		t.Fatalf("status %+v", c)
	}
}

func TestUnknownEffectsWinOverEveryLaterReason(t *testing.T) {
	expire := func(f *childEnv) { f.exec("UPDATE cli_accounts SET state='reconnect'") }
	lost := unattended.Outcome{}
	known := unattended.Outcome{Known: true, Launched: true, Status: "failed"}
	for name, run := range map[string]func(f *childEnv, id, agent int64){
		"lost, then signed out": func(f *childEnv, _, _ int64) {
			f.ended("c1-turn", lost)
			expire(f)
		},
		"signed out, then lost": func(f *childEnv, _, _ int64) {
			expire(f)
			f.ended("c1-turn", lost)
		},
		"stopped, then lost": func(f *childEnv, _, _ int64) {
			f.stop()
			f.ended("c1-turn", lost)
		},
		"lost, then stopped": func(f *childEnv, _, _ int64) {
			f.ended("c1-turn", lost)
			f.stop()
		},
		"lost in the runtime, then signed out before the worker answered": func(f *childEnv, id, agent int64) {
			f.runtime.outcome = string(TurnEffectsUnknown)
			f.finish(agent)
			f.tick()
			f.expect(id, "running")
			expire(f)
			f.ended("c1-turn", known)
		},
		"lost in the runtime with a reason on the row": func(f *childEnv, id, agent int64) {
			f.exec("UPDATE conversation_children SET result='login_required' WHERE id=?", id)
			f.runtime.outcome = string(TurnEffectsUnknown)
			f.finish(agent)
			f.ended("c1-turn", known)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCodingEnv(t)
			id := f.runningCodingChild(f.choose())
			agent := f.expect(id, "running")
			f.claim(id, "c1-turn")
			run(f, id, agent)
			f.tick()
			f.tick()
			f.expect(id, "failed")
			if c := f.status(id); c.Result != unattended.ReasonUnknown || c.Reply != "" {
				t.Fatalf("status %+v", c)
			}
		})
	}
}

func TestAnEndReadBeforeAStopIsNotWrittenOverIt(t *testing.T) {
	for _, outcome := range []TurnResult{TurnApprovalExpired, TurnLoginRequired, ""} {
		t.Run("read "+string(outcome), func(t *testing.T) {
			f := newCodingEnv(t)
			id := f.runningCodingChild(f.choose())
			agent := f.expect(id, "running")
			f.claim(id, "c1-turn")
			f.runtime.outcome = string(outcome)
			f.finish(agent)
			f.whenRead(agent, func() {
				f.stop()
				f.ended("c1-turn", unattended.Outcome{Known: true, Launched: true, Status: "stopped"})
			})
			f.tick()
			f.tick()
			f.expect(id, "stopped")
			if c := f.status(id); c.Result != "" || c.Reply != "" {
				t.Fatalf("status %+v", c)
			}
		})
	}
}

func TestAKindThatIsNotReadyRefusesNothing(t *testing.T) {
	f := newCodingEnv(t)
	work := f.codingWork(f.runningCodingChild(f.choose()))
	spaces := f.svc.childAccess
	f.svc.childAccess = nil
	tx, err := f.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	err = f.kind().Allowed(t.Context(), tx, work)
	if _, refused := unattended.AsRefusal(err); err == nil || refused {
		t.Fatalf("allowed = %v", err)
	}
	f.svc.childAccess = spaces
	if err := f.kind().Allowed(t.Context(), tx, work); err != nil {
		t.Fatalf("ready = %v", err)
	}
}

func TestALaterRoundIsNotSentToAModelTheOwnerPutInItsPlace(t *testing.T) {
	f := newCodingEnv(t)
	id := f.runningCodingChild(f.choose())
	agent := f.expect(id, "running")
	f.launchedAndEnded(id)
	f.finish(agent)
	f.tick()
	f.expect(id, "done")
	if err := f.svc.ActOnChild(t.Context(), f.p, f.sub, "send", ChildAction{ID: id, Round: 1, Text: "more"}); err != nil {
		t.Fatal(err)
	}
	f.rt.mu.Lock()
	f.rt.models[agent] = agentrt.ModelRef{Provider: "script", ModelID: "script-1"}
	sent := len(f.rt.inputs[agent])
	f.rt.mu.Unlock()
	clear(f.runtime.status)
	f.tick()
	f.expect(id, "failed")
	if n := len(f.rt.inputs[agent]); n != sent {
		t.Fatalf("the message reached the other model: %d inputs, want %d", n, sent)
	}
	if c := f.status(id); c.Result != unattended.ReasonUnavailable {
		t.Fatalf("status %+v", c)
	}
}

func TestAServerModelsAnswerReadBeforeAStopIsNotWrittenOverIt(t *testing.T) {
	f := newChildEnv(t)
	id := f.queue("a")
	f.tick()
	agent := f.expect(id, "running")
	f.finish(agent)
	f.whenRead(agent, f.stop)
	f.tick()
	f.tick()
	f.expect(id, "stopped")
	if c := f.status(id); c.Reply != "" {
		t.Fatalf("status %+v", c)
	}
}

func (f *childEnv) claimOnly(id int64, turn string) {
	f.t.Helper()
	w := f.codingWork(id)
	f.inTx(func(tx *sql.Tx) error {
		_, _, err := unattended.Claim(f.t.Context(), tx, w, "", turn, "sent", time.Now())
		return err
	})
}

func TestAClaimedTurnThatNeverLaunchedEndsWithItsChild(t *testing.T) {
	for name, c := range map[string]struct {
		outcome       TurnResult
		state, result string
	}{
		"another model answered": {TurnOK, "failed", unattended.ReasonUnavailable},
		"failed":                 {TurnFailed, "failed", ""},
		"limit":                  {TurnLimit, "failed", string(TurnLimit)},
		"unknown effects":        {TurnEffectsUnknown, "failed", string(TurnEffectsUnknown)},
		"stopped":                {TurnStopped, "failed", string(TurnStopped)},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCodingEnv(t)
			id := f.runningCodingChild(f.choose())
			f.claimOnly(id, "c1-turn")
			f.runtime.outcome = string(c.outcome)
			f.finish(f.expect(id, "running"))
			f.tick()
			if got := f.owed("c1-turn"); got != unattended.ReasonStopped {
				t.Fatalf("the stop that is owed = %q", got)
			}
			f.expect(id, "running")
			f.ended("c1-turn", unattended.Outcome{Known: true})
			f.tick()
			f.expect(id, c.state)
			if got := f.status(id); got.Reply != "" || got.Result != c.result {
				t.Fatalf("status %+v", got)
			}
		})
	}
}

func TestALaunchedTurnWhoseEndIsNotConfirmedIsNotStoppedByItsChild(t *testing.T) {
	for name, c := range map[string]struct {
		outcome       TurnResult
		status        string
		state, result string
	}{
		"done":    {TurnOK, "ok", "done", ""},
		"failed":  {TurnFailed, "failed", "failed", ""},
		"limit":   {TurnLimit, "failed", "failed", string(TurnLimit)},
		"stopped": {TurnStopped, "stopped", "failed", string(TurnStopped)},
	} {
		t.Run(name, func(t *testing.T) {
			f := newCodingEnv(t)
			id := f.runningCodingChild(f.choose())
			f.claim(id, "c1-turn")
			f.runtime.outcome = string(c.outcome)
			f.finish(f.expect(id, "running"))
			for range 3 {
				f.tick()
				f.expect(id, "running")
				if got := f.owed("c1-turn"); got != "" {
					t.Fatalf("the stop that is owed = %q", got)
				}
			}
			f.ended("c1-turn", unattended.Outcome{Known: true, Launched: true, Status: c.status})
			f.tick()
			f.expect(id, c.state)
			if got := f.status(id); got.Result != c.result || (got.Reply != "") != (c.state == "done") {
				t.Fatalf("status %+v", got)
			}
		})
	}
}
