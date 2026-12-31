package conversations

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/agentrt"
)

var codexModel = agentrt.ModelRef{Provider: "cli-codex", ModelID: "default", Account: "codex.1"}

type goOnWorld struct {
	*attemptEnv
	guarded []string
	refusal error
}

func newGoOnWorld(t *testing.T) *goOnWorld {
	t.Helper()
	w := &goOnWorld{attemptEnv: newAttemptEnv(t)}
	w.runs(codexModel)
	return w
}

func (w *goOnWorld) runs(m agentrt.ModelRef) {
	w.rt.mu.Lock()
	defer w.rt.mu.Unlock()
	w.rt.models[w.agent] = m
}

func (w *goOnWorld) goOn(user int64) error {
	w.t.Helper()
	return w.svc.GoOn(w.t.Context(), GoOn{
		Ref: Ref{Workspace: w.ws, User: user, Conversation: w.c.ID}, Model: codexModel, Turn: "a", Wait: 2, Fresh: true,
		Guard: func(ctx context.Context, tx *sql.Tx, attempt string) error {
			w.guarded = append(w.guarded, attempt)
			if w.refusal != nil {
				return w.refusal
			}
			_, err := tx.ExecContext(ctx, `INSERT INTO touches VALUES (-1)`)
			return err
		},
	})
}

func (w *goOnWorld) sent() []agentrt.ContinueBody {
	w.rt.mu.Lock()
	defer w.rt.mu.Unlock()
	return append([]agentrt.ContinueBody(nil), w.rt.continueBodies...)
}

func (w *goOnWorld) sending(attempt string) Sending {
	w.t.Helper()
	tx, err := w.db.BeginTx(w.t.Context(), nil)
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	state, err := GoingOn(w.t.Context(), tx, w.c.ID, attempt)
	if err != nil {
		w.t.Fatal(err)
	}
	return state
}

func TestGoingOnSendsTheLimitedTurnUnattendedOnTheSameModel(t *testing.T) {
	w := newGoOnWorld(t)
	if err := w.goOn(w.owner.id); err != nil {
		t.Fatal(err)
	}
	sent := w.sent()
	if len(sent) != 1 || !sent[0].Automatic || !sent[0].Unattended || sent[0].LimitTurn != "a" || !sent[0].LimitFresh {
		t.Fatalf("sent %+v", sent)
	}
	if len(w.guarded) != 1 || w.countRows(`SELECT count(*) FROM continue_attempts WHERE id = ? AND wait_count = 2 AND wait_account = '' AND submission_id > 0`, w.guarded[0]) != 1 {
		t.Fatalf("guarded %v, attempts %v", w.guarded, w.states())
	}
}

func TestGoingOnIsRecordedOnlyWhenItsGuardAgrees(t *testing.T) {
	w := newGoOnWorld(t)
	w.refusal = errors.New("the routine changed")
	if err := w.goOn(w.owner.id); !errors.Is(err, w.refusal) {
		t.Fatalf("err = %v", err)
	}
	if len(w.sent()) != 0 || w.rows() != 0 || w.countRows(`SELECT count(*) FROM touches WHERE conversation_id = -1`) != 0 {
		t.Fatalf("sent %d, attempts %v", len(w.sent()), w.states())
	}
}

func TestGoingOnIsForTheSameOwnerModelAndAnUnsharedChatOnly(t *testing.T) {
	for name, change := range map[string]func(w *goOnWorld) int64{
		"another person": func(w *goOnWorld) int64 { return w.owner.id + 1 },
		"another account": func(w *goOnWorld) int64 {
			other := codexModel
			other.Account = "codex.2"
			w.runs(other)
			return w.owner.id
		},
		"another model": func(w *goOnWorld) int64 {
			w.runs(agentrt.ModelRef{Provider: "backup", ModelID: "b-1"})
			return w.owner.id
		},
		"a participant": func(w *goOnWorld) int64 {
			other := w.invite(w.owner, w.ws, "other@example.com")
			w.exec(`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'participant')`, w.c.ID, other.id)
			return w.owner.id
		},
		"a viewer": func(w *goOnWorld) int64 {
			other := w.invite(w.owner, w.ws, "other@example.com")
			w.exec(`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'viewer')`, w.c.ID, other.id)
			return w.owner.id
		},
		"a disabled owner": func(w *goOnWorld) int64 {
			w.exec(disableOwnerSQL, w.owner.id)
			return w.owner.id
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newGoOnWorld(t)
			if err := w.goOn(change(w)); !errors.Is(err, ErrInactive) {
				t.Fatalf("err = %v", err)
			}
			if len(w.sent()) != 0 || len(w.guarded) != 0 || w.rows() != 0 {
				t.Fatalf("sent %d, guarded %v", len(w.sent()), w.guarded)
			}
		})
	}
}

func TestASendingThatWasRefusedIsToldFromOneThatIsNotKnown(t *testing.T) {
	for reason, over := range map[string]bool{"busy": false, "moved": true} {
		t.Run(reason, func(t *testing.T) {
			w := newGoOnWorld(t)
			w.rt.continueErr = &agentrt.StatusError{Code: http.StatusConflict, Reason: reason}
			if err := w.goOn(w.owner.id); err == nil || errors.Is(err, ErrInactive) != over {
				t.Fatalf("err = %v", err)
			}
			w.mustBe(attemptRefused)
			if got := w.sending(w.guarded[0]); got != SendingRefused {
				t.Fatalf("sending = %v", got)
			}
			if got := w.sending("another"); got != SendingLost {
				t.Fatalf("an unknown sending = %v", got)
			}
			w.exec(`UPDATE continue_attempts SET state = 'pending', ended_at = NULL`)
			if got := w.sending(w.guarded[0]); got != SendingUnsettled {
				t.Fatalf("a pending sending = %v", got)
			}
		})
	}
}

func TestATurnThatArrivesFirstRecordsItsSendingOnceAndOnlyForItsChat(t *testing.T) {
	w := newGoOnWorld(t)
	if err := w.goOn(w.owner.id); err != nil {
		t.Fatal(err)
	}
	attempt := w.guarded[0]
	w.exec(`UPDATE continue_attempts SET state = 'pending', submission_id = 0, ended_at = NULL WHERE id = ?`, attempt)
	record := func(conversation, submission int64) int {
		t.Helper()
		if err := w.svc.RecordGoneOn(t.Context(), conversation, attempt, submission); err != nil {
			t.Fatal(err)
		}
		return w.countRows(`SELECT submission_id FROM continue_attempts WHERE id = ?`, attempt)
	}
	if got := record(w.c.ID+1, 70); got != 0 {
		t.Fatalf("another chat recorded submission %d", got)
	}
	if got := record(w.c.ID, 71); got != 71 {
		t.Fatalf("submission = %d", got)
	}
	if got := record(w.c.ID, 72); got != 71 {
		t.Fatalf("recorded again as %d", got)
	}
}

func TestTheOwnerSeesAndStopsTheWaitOfACodingAgentsRun(t *testing.T) {
	r := newRoutineWait(t)
	r.exec(`UPDATE routine_runs SET wait_reason = 'limit', wait_until = '2026-12-01T14:00:00.000Z', acceptance = 'x' WHERE id = ?`, r.run)
	r.exec(`INSERT INTO unattended_turns (kind, item, turn, conversation_id, workspace_id, user_id, cli, model, account, login, state, waits, created_at) VALUES ('routine', '1:w1', 'w', ?, ?, ?, 'codex', 'default', 'codex.1', 1, 'claimed', 1, 1)`, r.id, r.ws, r.owner.id)
	url := path(r.ws, fmt.Sprintf("/%d/limit-wait", r.id))
	other := r.invite(r.owner, r.ws, "other@example.com")
	other.expect(http.StatusNotFound, http.MethodGet, url, nil)
	other.expect(http.StatusNotFound, http.MethodDelete, url, nil)
	open := func() int { return r.countRows(`SELECT count(*) FROM unattended_turns WHERE state <> 'ended'`) }
	if at := decode[map[string]string](t, r.owner.expect(http.StatusOK, http.MethodGet, url, nil))["at"]; at != "2026-12-01T14:00:00.000Z" || open() != 1 {
		t.Fatalf("at = %q, %d open", at, open())
	}
	r.owner.expect(http.StatusNoContent, http.MethodDelete, url, nil)
	if open() != 0 || r.countRows(`SELECT count(*) FROM unattended_turns WHERE stop_reason = 'stopped'`) != 1 {
		t.Fatal("the wait goes on after its owner stopped it")
	}
	if at := decode[map[string]string](t, r.owner.expect(http.StatusOK, http.MethodGet, url, nil))["at"]; at != "" {
		t.Fatalf("a stopped wait is still shown until %q", at)
	}
}
