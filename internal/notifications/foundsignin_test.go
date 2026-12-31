package notifications_test

import (
	"context"
	"testing"

	"taskto.ai/taskto/internal/notifications"
)

func (w *world) foundSignIn(owner int64) int64 {
	w.t.Helper()
	var id int64
	if err := w.db.QueryRow(`INSERT INTO found_sign_ins (user_id, browser, os, started_at, ended_at, desktop_logins_ended, access_ended)
		VALUES (?, 'Chrome', 'Linux', '', '', 1, 2) RETURNING id`, owner).Scan(&id); err != nil {
		w.t.Fatal(err)
	}
	return id
}

func (w *world) noteFound(user, found int64) {
	w.t.Helper()
	tx, err := w.db.Begin()
	if err != nil {
		w.t.Fatal(err)
	}
	if err := notifications.NoteFoundSignIn(context.Background(), tx, user, found); err != nil {
		w.t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		w.t.Fatal(err)
	}
}

func TestAFoundSignInIsToldOnceAndSaysNothingOfWhatItDid(t *testing.T) {
	w := newWorld(t, true)
	device := w.newDevice("laptop")
	w.subscribe(w.bob, device)
	found := w.foundSignIn(w.bob.id)
	w.noteFound(w.bob.id, found)
	w.noteFound(w.bob.id, found)
	got := w.inbox(w.bob, "").Notifications
	if len(got) != 1 || got[0].Kind != notifications.KindSignInFound || len(got[0].Params) != 0 ||
		got[0].Target.Section != "settings" || got[0].Target.Item != "sessions" {
		t.Fatalf("inbox = %+v", got)
	}
	if n := w.count("push_deliveries", "1=1"); n != 1 {
		t.Errorf("%d pushes, want 1", n)
	}
	if n := len(w.inbox(w.owner, "").Notifications); n != 0 {
		t.Errorf("another person has %d notices", n)
	}
}

func TestANoticeOfAnotherPersonsFoundSignInShowsNothing(t *testing.T) {
	w := newWorld(t, true)
	w.noteFound(w.bob.id, w.foundSignIn(w.owner.id))
	if got := w.inbox(w.bob, "").Notifications; len(got) != 1 || got[0].Kind != notifications.KindChanged {
		t.Fatalf("inbox = %+v", got)
	}
}

func TestAFoundSignInIsToldWhereThePersonLastWasAndNotInASuspendedWorkspace(t *testing.T) {
	w := newWorld(t, true)
	var other int64
	if err := w.db.QueryRow(`INSERT INTO workspaces (name) VALUES ('Other') RETURNING id`).Scan(&other); err != nil {
		t.Fatal(err)
	}
	in := func() (ws int64) {
		t.Helper()
		if err := w.db.QueryRow(`SELECT workspace_id FROM notifications ORDER BY id DESC LIMIT 1`).Scan(&ws); err != nil {
			t.Fatal(err)
		}
		return ws
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := w.db.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, other, w.bob.id)
	w.noteFound(w.bob.id, w.foundSignIn(w.bob.id))
	if got := in(); got != w.ws {
		t.Errorf("with no conversation: workspace %d, want %d", got, w.ws)
	}
	exec(`INSERT INTO conversations (workspace_id, owner_id, agent_id, title) VALUES (?, ?, 42, 'Plan')`, other, w.bob.id)
	w.noteFound(w.bob.id, w.foundSignIn(w.bob.id))
	if got := in(); got != other {
		t.Errorf("workspace %d, want that of the latest conversation, %d", got, other)
	}
	exec(`INSERT INTO workspace_deletions (workspace_id, workspace_created_at, requested_by, requested_at, purge_after)
		SELECT id, created_at, ?, strftime('%Y-%m-%dT%H:%M:%fZ', 'now'), strftime('%Y-%m-%dT%H:%M:%fZ', 'now', '+30 days') FROM workspaces WHERE id = ?`, w.owner.id, other)
	w.noteFound(w.bob.id, w.foundSignIn(w.bob.id))
	if got := in(); got != w.ws {
		t.Errorf("with that workspace suspended: workspace %d, want %d", got, w.ws)
	}
}
