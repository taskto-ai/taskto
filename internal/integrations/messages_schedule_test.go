package integrations

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"
)

func TestMessagePollingSchedule(t *testing.T) {
	e := newEnv(t, "")
	owner, ws := e.setup()
	create := func(name string) int64 {
		return e.create(owner, ws, map[string]any{"provider": "email_imap", "name": name, "settings": map[string]string{"host": "mail.example.com", "port": "993", "username": "user@example.com"}, "secrets": map[string]string{"password": "password"}}).ID
	}
	id := create("mail")
	disabled := create("disabled")
	expect(t, owner.do(http.MethodPatch, wsPath(ws, fmt.Sprintf("integrations/%d", disabled)), map[string]any{"disabled": true}), http.StatusOK)
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	e.svc.now = func() time.Time { return now }
	state := map[int64]messagePollState{}
	calls := 0
	failure := true
	refused := false
	poll := func(_ context.Context, workspace, integration int64) error {
		if workspace != ws || integration != id {
			t.Fatalf("unexpected mailbox %d/%d", workspace, integration)
		}
		calls++
		if failure {
			if refused {
				return errIMAPCredentialsRefused
			}
			return errors.New("failure")
		}
		return nil
	}
	pass := func() { e.svc.messagePollPass(context.Background(), state, poll) }
	pass()
	if calls != 1 || state[id].next.Sub(now) != 2*time.Minute {
		t.Fatal("first failure schedule", state, calls)
	}
	pass()
	if calls != 1 {
		t.Fatal("polled before due")
	}
	now = state[id].next
	refused = true
	pass()
	if calls != 2 || state[id].next.Sub(now) != 4*time.Minute || !state[id].credentialsRefused {
		t.Fatal("backoff", state, calls)
	}
	for range 8 {
		now = state[id].next
		pass()
	}
	if state[id].next.Sub(now) != time.Hour {
		t.Fatal("backoff cap", state[id])
	}
	failure = false
	now = state[id].next
	pass()
	if state[id].failures != 0 || state[id].credentialsRefused || state[id].next.Sub(now) != 2*time.Minute {
		t.Fatal("success reset", state[id])
	}
	expect(t, owner.do(http.MethodPatch, wsPath(ws, fmt.Sprintf("integrations/%d", id)), map[string]any{"disabled": true}), http.StatusOK)
	pass()
	if len(state) != 0 {
		t.Fatal("disabled mailbox retained", state)
	}
}

func TestScheduledMailboxRequiresTarget(t *testing.T) {
	e := newEnv(t, "")
	owner, ws := e.setup()
	in := e.create(owner, ws, map[string]any{"provider": "email_imap", "name": "mail", "settings": map[string]string{"host": "mail.example.com", "port": "993", "username": "user@example.com"}, "secrets": map[string]string{"password": "password"}})
	e.svc.UseMessages(nil, &pollTargets{})
	opens := 0
	state := map[int64]messagePollState{}
	e.svc.messagePollPass(context.Background(), state, func(ctx context.Context, workspace, id int64) error {
		return e.svc.pollMailboxWith(ctx, workspace, id, func(context.Context, Credentials) (mailboxPoll, error) { opens++; return nil, nil })
	})
	if opens != 0 || state[in.ID].failures != 0 {
		t.Fatalf("unapproved mailbox: opens %d, state %+v", opens, state[in.ID])
	}
}
