package conversations

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentrt"
)

var errGuarded = errors.New("the guard refused")

func guardedStart(owner *client, workspace int64, guard func(context.Context, *sql.Tx) error) Start {
	return Start{
		Workspace: workspace, User: owner.id, Prompt: "Do work", Guard: guard,
		Origin: Origin{Kind: "routine", Key: "routine-run:41", RoutineID: 7},
	}
}

func (e *env) linked(key string) int {
	e.t.Helper()
	var n int
	if err := e.db.QueryRow(`SELECT count(*) FROM conversations WHERE origin = ?`, key).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func TestAGuardThatRefusesAtTheConversationWriteLeavesNoConversationAndNoTurn(t *testing.T) {
	e := newEnv(t, false)
	owner, workspace := e.setup()
	st := guardedStart(owner, workspace, func(context.Context, *sql.Tx) error { return errGuarded })
	if _, err := e.svc.Start(context.Background(), st); !errors.Is(err, errGuarded) {
		t.Fatalf("err = %v", err)
	}
	if n := e.linked("routine-run:41"); n != 0 || len(e.rt.inputs) != 0 {
		t.Fatalf("linked = %d, inputs = %v", n, e.rt.inputs)
	}
}

func TestAGuardThatRefusesRightBeforeTheFirstTurnSubmitsNothing(t *testing.T) {
	e := newEnv(t, false)
	owner, workspace := e.setup()
	calls := 0
	st := guardedStart(owner, workspace, func(context.Context, *sql.Tx) error {
		calls++
		if calls == 2 {
			return errGuarded
		}
		return nil
	})
	if _, err := e.svc.Start(context.Background(), st); !errors.Is(err, errGuarded) {
		t.Fatalf("err = %v", err)
	}
	if n := e.linked("routine-run:41"); n != 1 || len(e.rt.inputs) != 0 {
		t.Fatalf("linked = %d, inputs = %v", n, e.rt.inputs)
	}
}

func TestTheGuardRunsInTheTransactionOfTheConversationWriteAndOfTheAdmission(t *testing.T) {
	e := newEnv(t, false)
	owner, workspace := e.setup()
	var seen []*sql.Tx
	st := guardedStart(owner, workspace, func(_ context.Context, tx *sql.Tx) error {
		seen = append(seen, tx)
		var n int
		return tx.QueryRow(`SELECT 1`).Scan(&n)
	})
	if _, err := e.svc.Start(context.Background(), st); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 2 || seen[0] == nil || seen[1] == nil {
		t.Fatalf("the guard ran %d times", len(seen))
	}
}

func TestACrashBetweenTheRuntimeCreateAndTheOriginWriteMakesNoSecondRuntimeConversation(t *testing.T) {
	e := newEnv(t, false)
	owner, workspace := e.setup()
	crash := true
	st := guardedStart(owner, workspace, func(context.Context, *sql.Tx) error {
		if crash {
			crash = false
			return errGuarded
		}
		return nil
	})
	if _, err := e.svc.Start(context.Background(), st); !errors.Is(err, errGuarded) {
		t.Fatalf("err = %v", err)
	}
	started, err := e.svc.Start(context.Background(), st)
	if err != nil {
		t.Fatal(err)
	}
	if len(e.rt.created) != 1 || e.linked("routine-run:41") != 1 || started.Conversation.agentID != 101 {
		t.Fatalf("runtime conversations = %d, linked = %d, agent = %d", len(e.rt.created), e.linked("routine-run:41"), started.Conversation.agentID)
	}
}

func TestAModelTheRuntimeNoLongerKnowsIsNotAnOutage(t *testing.T) {
	e := newEnv(t, false)
	owner, workspace := e.setup()
	e.rt.err = &agentrt.StatusError{Code: http.StatusBadRequest, Message: "unknown model", Reason: "unknown_model"}
	_, err := e.svc.Start(context.Background(), guardedStart(owner, workspace, nil))
	if !errors.Is(err, ErrModelUnknown) || errors.Is(err, ErrRuntimeDown) {
		t.Fatalf("err = %v", err)
	}
	e.rt.err = &agentrt.StatusError{Code: http.StatusInternalServerError, Message: "boom"}
	if _, err := e.svc.Start(context.Background(), guardedStart(owner, workspace, nil)); !errors.Is(err, ErrRuntimeDown) {
		t.Fatalf("err = %v", err)
	}
}

func TestASettledTurnIsSettledEvenWhenTheMessagesCannotBeRead(t *testing.T) {
	e := newEnv(t, false)
	owner, workspace := e.setup()
	st := guardedStart(owner, workspace, nil)
	started, err := e.svc.Start(context.Background(), st)
	if err != nil {
		t.Fatal(err)
	}
	e.rt.mu.Lock()
	e.rt.messagesErr = errors.New("messages unavailable")
	e.rt.mu.Unlock()
	out, err := e.svc.Outcome(context.Background(), refOf(owner, workspace, st.Origin.Key, started.Conversation), started.Submission, time.Second)
	if err != nil || !out.Settled || out.Status != "done" || out.Reply != "" {
		t.Fatalf("outcome = %+v, %v", out, err)
	}
}
