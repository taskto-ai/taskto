package conversations

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/agentrt"
)

func endedRun(t *testing.T) (*attemptEnv, GoOn, *[]string) {
	t.Helper()
	a := newAttemptEnv(t)
	model := agentrt.ModelRef{Provider: "cli-codex", ModelID: "default", Account: "codex.1"}
	a.rt.mu.Lock()
	a.rt.models[a.agent] = model
	a.rt.mu.Unlock()
	guarded := &[]string{}
	return a, GoOn{
		Ref: Ref{Workspace: a.ws, User: a.owner.id, Conversation: a.c.ID}, Model: model, Ended: 41, Wait: 1,
		Guard: func(_ context.Context, _ *sql.Tx, attempt string) error {
			*guarded = append(*guarded, attempt)
			return nil
		},
	}, guarded
}

func TestGoingOnFromAnEndedRunNamesTheSubmissionItEndedWith(t *testing.T) {
	a, g, guarded := endedRun(t)
	if err := a.svc.GoOn(t.Context(), g); err != nil {
		t.Fatal(err)
	}
	a.rt.mu.Lock()
	defer a.rt.mu.Unlock()
	if len(a.rt.continueBodies) != 1 || len(*guarded) != 1 {
		t.Fatalf("sent %d, guarded %v", len(a.rt.continueBodies), *guarded)
	}
	if sent := a.rt.continueBodies[0]; sent.EndedSubmission != 41 || sent.Automatic || !sent.Unattended || sent.LimitTurn != "" {
		t.Fatalf("sent %+v", sent)
	}
}

func TestGoingOnFromAnEndedRunIsNotForAChatSharedSinceOrAnotherAccount(t *testing.T) {
	for name, change := range map[string]func(*attemptEnv, *GoOn){
		"a participant": func(a *attemptEnv, _ *GoOn) {
			other := a.invite(a.owner, a.ws, "other@example.com")
			if _, err := a.db.Exec(`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'participant')`, a.c.ID, other.id); err != nil {
				a.t.Fatal(err)
			}
		},
		"another account": func(_ *attemptEnv, g *GoOn) { g.Model.Account = "codex.2" },
		"another person":  func(_ *attemptEnv, g *GoOn) { g.User++ },
	} {
		t.Run(name, func(t *testing.T) {
			a, g, guarded := endedRun(t)
			change(a, &g)
			if err := a.svc.GoOn(t.Context(), g); !errors.Is(err, ErrInactive) || len(*guarded) != 0 || len(a.rt.continueBodies) != 0 {
				t.Fatalf("err = %v, guarded %v, sent %d", err, *guarded, len(a.rt.continueBodies))
			}
		})
	}
}

func TestAnEndedRunThatMovedOnIsRefusedAndNotLost(t *testing.T) {
	a, g, guarded := endedRun(t)
	a.rt.continueErr = &agentrt.StatusError{Code: http.StatusConflict, Reason: "moved"}
	if err := a.svc.GoOn(t.Context(), g); !errors.Is(err, ErrInactive) {
		t.Fatalf("err = %v", err)
	}
	tx, err := a.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if state, err := GoingOn(t.Context(), tx, a.c.ID, (*guarded)[0]); err != nil || state != SendingRefused {
		t.Fatalf("sending = %v, %v", state, err)
	}
}

func TestOnlyARunsLaterAttemptIsFoundByItsOwnSubmission(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	started, err := e.svc.Start(t.Context(), Start{Workspace: ws, User: owner.id, Prompt: "Do work", Origin: Origin{Kind: "routine", Key: "routine-run:70"}})
	if err != nil {
		t.Fatal(err)
	}
	later := started.Submission + 1
	for _, q := range []struct {
		text string
		args []any
	}{
		{`INSERT INTO routines (id, workspace_id, owner_id, title, prompt, calendar, notify) VALUES (1, ?, ?, 'r', 'p', '{}', 'always')`, []any{ws, owner.id}},
		{`INSERT INTO routine_runs (id, routine_id, occurrence, state, conversation_id, submission_id) VALUES (70, 1, 'o', 'running', ?, ?)`, []any{started.Conversation.ID, later}},
	} {
		if _, err := e.db.Exec(q.text, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	find := func() error {
		_, err := e.svc.agentConversation(t.Context(), refOf(owner, ws, "routine-run:70", started.Conversation), sql.NullInt64{Int64: later, Valid: true})
		return err
	}
	if err := find(); !errors.Is(err, errNotFound) {
		t.Fatalf("a first attempt with another submission = %v", err)
	}
	if _, err := e.db.Exec(`UPDATE routine_runs SET attempt = 2 WHERE id = 70`); err != nil {
		t.Fatal(err)
	}
	if err := find(); err != nil {
		t.Fatalf("the second attempt = %v", err)
	}
}
