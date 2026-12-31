package notifications_test

import (
	"testing"

	"taskto.ai/taskto/internal/notifications"
)

func TestTheNoticeOfRoutinesARestorePausedOpensTheRoutinesOfItsReaderOnly(t *testing.T) {
	w := newWorld(t, true)
	tx, err := w.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := notifications.Add(t.Context(), tx, notifications.Notice{UserID: w.bob.id, WorkspaceID: w.ws, Kind: notifications.KindRoutineDisabled,
		Ref: notifications.Ref{Result: "restore"}, DedupeKey: "restore:1"}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	items := w.inbox(w.bob, "").Notifications
	if len(items) != 1 || items[0].Kind != notifications.KindRoutineDisabled || len(items[0].Params) != 1 || items[0].Params["reason"] != "restore" ||
		items[0].Target != (notifications.Target{Section: "conversations", Item: "routines"}) {
		t.Fatalf("the owner's inbox: %+v", items)
	}
	if others := w.inbox(w.owner, "").Notifications; len(others) != 0 {
		t.Fatalf("another member's inbox: %+v", others)
	}
	for _, q := range []string{`DROP TRIGGER notifications_membership_ended`, `DELETE FROM memberships WHERE user_id = (SELECT user_id FROM notifications)`} {
		if _, err := w.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	left, err := w.svc.ItemOf(t.Context(), w.bob.id, items[0].ID)
	if err != nil || left.Kind != notifications.KindChanged || len(left.Params) != 0 {
		t.Fatalf("the notice of someone who left the workspace: %+v, %v", left, err)
	}
}
