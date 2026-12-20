package notifications_test

import (
	"context"
	"testing"

	"taskto.ai/taskto/internal/notifications"
)

func TestAFailedRoutineNoticeCarriesOnlyTheClosedReasonAndTheClass(t *testing.T) {
	w := newWorld(t, true)
	var routine int64
	if err := w.db.QueryRow(`INSERT INTO routines (workspace_id, owner_id, title, prompt, calendar, notify) VALUES (?, ?, 'Nightly', 'secret prompt text', '{}', 'agent') RETURNING id`, w.ws, w.owner.id).Scan(&routine); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name, state, code, class string
		reason, wantClass        string
	}{
		{"refused for approval", "failed", "agent_approval_unavailable", "write", "agent_approval_unavailable", "write"},
		{"failed another way after a refusal", "failed", "routine_run_failed", "write", "", ""},
		{"finished after a refusal", "done", "", "write", "", ""},
		{"refused with no class recorded", "failed", "agent_approval_unavailable", "", "", ""},
	}
	for i, tc := range cases {
		var run int64
		if err := w.db.QueryRow(`INSERT INTO routine_runs (routine_id, occurrence, state, error_code, refused_class, note) VALUES (?, ?, ?, ?, ?, 'a note') RETURNING id`,
			routine, "refusal-"+tc.name, tc.state, tc.code, tc.class).Scan(&run); err != nil {
			t.Fatal(err)
		}
		tx, err := w.db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if err := notifications.Add(context.Background(), tx, notifications.Notice{UserID: w.owner.id, WorkspaceID: w.ws, Kind: notifications.KindRoutineFailed, Ref: notifications.Ref{Routine: routine, Run: run}}); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		items := w.inbox(w.owner, "").Notifications
		if len(items) != i+1 {
			t.Fatalf("%s: %d notices", tc.name, len(items))
		}
		got := items[0].Params
		if got["reason"] != tc.reason || got["class"] != tc.wantClass {
			t.Fatalf("%s: params = %v", tc.name, got)
		}
		for key := range got {
			if key != "title" && key != "note" && key != "reason" && key != "class" {
				t.Fatalf("%s: unexpected param %q", tc.name, key)
			}
		}
	}
}

func TestAnotherMembersInboxNeverShowsARefusedRoutinesReason(t *testing.T) {
	w := newWorld(t, true)
	var routine, run int64
	if err := w.db.QueryRow(`INSERT INTO routines (workspace_id, owner_id, title, prompt, calendar, notify) VALUES (?, ?, 'Nightly', 'p', '{}', 'agent') RETURNING id`, w.ws, w.owner.id).Scan(&routine); err != nil {
		t.Fatal(err)
	}
	if err := w.db.QueryRow(`INSERT INTO routine_runs (routine_id, occurrence, state, error_code, refused_class) VALUES (?, 'bob', 'failed', 'agent_approval_unavailable', 'write') RETURNING id`, routine).Scan(&run); err != nil {
		t.Fatal(err)
	}
	tx, err := w.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := notifications.Add(context.Background(), tx, notifications.Notice{UserID: w.bob.id, WorkspaceID: w.ws, Kind: notifications.KindRoutineFailed, Ref: notifications.Ref{Routine: routine, Run: run}}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	items := w.inbox(w.bob, "").Notifications
	if len(items) != 1 || items[0].Kind != notifications.KindChanged || len(items[0].Params) != 0 {
		t.Fatalf("another member's inbox: %+v", items)
	}
}
