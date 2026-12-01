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

func TestMailboxCredentialNoticeStreak(t *testing.T) {
	e := newEnv(t, "")
	owner, ws := e.setup()
	in := e.create(owner, ws, map[string]any{"provider": "email_imap", "name": "mail", "settings": map[string]string{"host": "mail.example.com", "port": "993", "username": "user@example.com"}, "secrets": map[string]string{"password": "password"}})
	member := e.invite(owner, ws, "member@example.com", "member")
	disabled := e.invite(owner, ws, "disabled@example.com", "admin")
	if _, err := e.db.Exec(`UPDATE users SET disabled_at = ? WHERE id = ?`, "2026-01-01", disabled.id); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	e.svc.now = func() time.Time { return now }
	state := map[int64]messagePollState{}
	result := errors.New("transient")
	pass := func() {
		e.svc.messagePollPass(context.Background(), state, func(context.Context, int64, int64) error { return result })
		now = state[in.ID].next
	}
	count := func() int {
		var n int
		if err := e.db.QueryRow(`SELECT count(*) FROM notifications WHERE kind = 'mailbox_login_refused'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	pass()
	if count() != 0 {
		t.Fatal("transient failure notified")
	}
	result = errIMAPCredentialsRefused
	pass()
	pass()
	if count() != 1 {
		t.Fatal("refusal should notify once", count())
	}
	var others int
	if err := e.db.QueryRow(`SELECT count(*) FROM notifications WHERE kind = 'mailbox_login_refused' AND user_id IN (?, ?)`, member.id, disabled.id).Scan(&others); err != nil || others != 0 {
		t.Fatalf("ineligible recipients: %d %v", others, err)
	}
	state = map[int64]messagePollState{}
	pass()
	if count() != 1 {
		t.Fatal("restart repeated notice", count())
	}
	if _, err := e.db.Exec(`DELETE FROM notifications WHERE kind = 'mailbox_login_refused'`); err != nil {
		t.Fatal(err)
	}
	pass()
	if count() != 0 {
		t.Fatal("retention caused another notice", count())
	}
	e.svc.UseMessages(nil, &pollTargets{allowed: true})
	open := func(context.Context, Credentials) (mailboxPoll, error) {
		return &fixtureMailbox{mailbox: imapMailbox{UIDValidity: 1, UIDNext: 2}}, nil
	}
	poll := func() error { return e.svc.pollMailboxWith(t.Context(), ws, in.ID, open) }
	if _, err := e.db.Exec(`CREATE TRIGGER reject_mailbox_reset BEFORE DELETE ON integration_mailbox_refusals BEGIN SELECT RAISE(ABORT, 'failed'); END`); err != nil {
		t.Fatal(err)
	}
	if err := poll(); err == nil {
		t.Fatal("poll succeeded without committing the streak reset")
	}
	if snapshot, err := e.store.imapSnapshot(t.Context(), ws, in.ID); err != nil || snapshot.Cursor != nil {
		t.Fatalf("cursor committed without streak reset: %+v %v", snapshot.Cursor, err)
	}
	if _, err := e.db.Exec(`DROP TRIGGER reject_mailbox_reset`); err != nil {
		t.Fatal(err)
	}
	if err := poll(); err != nil {
		t.Fatal(err)
	}
	result = errIMAPCredentialsRefused
	pass()
	if count() != 1 {
		t.Fatal("new streak was not notified", count())
	}
}

func TestMailboxNoticeRetriesAtomicallyAndChecksRevision(t *testing.T) {
	e := newEnv(t, "")
	owner, ws := e.setup()
	in := e.create(owner, ws, map[string]any{"provider": "email_imap", "name": "mail", "settings": map[string]string{"host": "mail.example.com", "port": "993", "username": "user@example.com"}, "secrets": map[string]string{"password": "password"}})
	var revision int64
	if err := e.db.QueryRow(`SELECT mailbox_revision FROM integrations WHERE id = ?`, in.ID).Scan(&revision); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`CREATE TRIGGER reject_mailbox_notice BEFORE INSERT ON notifications BEGIN SELECT RAISE(ABORT, 'failed'); END`); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := e.svc.store.recordMailboxRefusal(ctx, ws, in.ID, revision); err == nil {
		t.Fatal("notice failure lost")
	}
	var count int
	if err := e.db.QueryRow(`SELECT count(*) FROM integration_mailbox_refusals`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("streak committed without notice: %d %v", count, err)
	}
	if _, err := e.db.Exec(`DROP TRIGGER reject_mailbox_notice`); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.store.recordMailboxRefusal(ctx, ws, in.ID, revision); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`UPDATE integrations SET mailbox_revision = mailbox_revision + 1 WHERE id = ?`, in.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.store.recordMailboxRefusal(ctx, ws, in.ID, revision+1); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.store.recordMailboxRefusal(ctx, ws, in.ID, revision); err != nil {
		t.Fatal(err)
	}
	var streakRevision int64
	if err := e.db.QueryRow(`SELECT revision FROM integration_mailbox_refusals WHERE integration_id = ?`, in.ID).Scan(&streakRevision); err != nil || streakRevision != revision+1 {
		t.Fatalf("stale refusal replaced streak: %d %v", streakRevision, err)
	}
}
