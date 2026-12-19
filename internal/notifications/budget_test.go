package notifications_test

import (
	"context"
	"testing"

	"taskto.ai/taskto/internal/notifications"
)

func TestBudgetNoticesAreRenderedOnlyForTheirReaders(t *testing.T) {
	w := newWorld(t, true)
	tx, err := w.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	add := func(n notifications.Notice) {
		t.Helper()
		n.WorkspaceID = w.ws
		if err := notifications.Add(ctx, tx, n); err != nil {
			t.Fatal(err)
		}
	}
	add(notifications.Notice{UserID: w.bob.id, Kind: notifications.KindBudgetReached, Ref: notifications.Ref{Percent: 80}})
	add(notifications.Notice{UserID: w.owner.id, Kind: notifications.KindBudgetMemberReached, Ref: notifications.Ref{Percent: 100, User: w.bob.id}})
	add(notifications.Notice{UserID: w.mallory.id, Kind: notifications.KindBudgetMemberReached, Ref: notifications.Ref{Percent: 100, User: w.bob.id}})
	add(notifications.Notice{UserID: w.bob.id, Kind: notifications.KindBudgetReached, Ref: notifications.Ref{Percent: 55}, DedupeKey: "odd"})
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	own := w.inbox(w.bob, "").Notifications
	var got []notifications.Item
	for _, n := range own {
		if n.Kind == notifications.KindBudgetReached {
			got = append(got, n)
		}
	}
	if len(got) != 1 || got[0].Params["percent"] != "80" || got[0].Target.Section != "home" || len(got[0].Params) != 1 {
		t.Fatalf("person's notice = %+v", own)
	}
	admin := w.inbox(w.owner, "").Notifications
	if len(admin) != 1 || admin[0].Kind != notifications.KindBudgetMemberReached || admin[0].Params["name"] != "Bob" || admin[0].Params["percent"] != "100" || len(admin[0].Params) != 2 {
		t.Fatalf("admin's notice = %+v", admin)
	}
	member := w.inbox(w.mallory, "").Notifications
	if len(member) != 1 || member[0].Kind != notifications.KindChanged || len(member[0].Params) != 0 {
		t.Fatalf("a member who isn't an admin read %+v", member)
	}

	if _, err := w.db.Exec(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, w.ws, w.bob.id); err != nil {
		t.Fatal(err)
	}
	admin = w.inbox(w.owner, "").Notifications
	if len(admin) != 1 || admin[0].Kind != notifications.KindChanged {
		t.Fatalf("after the person left the admin read %+v", admin)
	}
}
