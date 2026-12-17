package notifications_test

import (
	"context"
	"fmt"
	"testing"

	"taskto.ai/taskto/internal/notifications"
)

func (w *world) node(owner int64, name string) int64 {
	w.t.Helper()
	var id int64
	if err := w.db.QueryRow(`INSERT INTO nodes(user_id,identity,credential_hash,name,os,version,address,phrase,expires_at,confirmed_at)
		VALUES(?,(SELECT cli_identity FROM users WHERE id=?),randomblob(32),?,'','','','a b c',0,1) RETURNING id`, owner, owner, name).Scan(&id); err != nil {
		w.t.Fatal(err)
	}
	return id
}

func (w *world) addNode(u *user, kind string, ref notifications.Ref, key string) {
	w.t.Helper()
	tx, err := w.db.Begin()
	if err != nil {
		w.t.Fatal(err)
	}
	if err := notifications.Add(context.Background(), tx, notifications.Notice{UserID: u.id, WorkspaceID: w.ws, Kind: kind, Ref: ref, DedupeKey: key}); err != nil {
		w.t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		w.t.Fatal(err)
	}
}

func TestTheNodeNoticesNameTheComputerAndOnlyForItsOwner(t *testing.T) {
	w := newWorld(t, true)
	node := w.node(w.bob.id, "Desk")
	var conv int64
	if err := w.db.QueryRow(`INSERT INTO conversations (workspace_id, owner_id, agent_id, title) VALUES (?, ?, 42, 'Plan') RETURNING id`, w.ws, w.bob.id).Scan(&conv); err != nil {
		t.Fatal(err)
	}
	w.addNode(w.bob, notifications.KindNodeWake, notifications.Ref{Node: node, Conversation: conv}, "wake:1")
	w.addNode(w.bob, notifications.KindNodeNewAddress, notifications.Ref{Node: node, Address: "203.0.113.9"}, "node:1:day")
	got := w.inbox(w.bob, "").Notifications
	if len(got) != 2 {
		t.Fatalf("inbox = %+v", got)
	}
	byKind := map[string]notifications.Item{}
	for _, it := range got {
		byKind[it.Kind] = it
	}
	wake, addr := byKind[notifications.KindNodeWake], byKind[notifications.KindNodeNewAddress]
	if wake.Params["name"] != "Desk" || wake.Target.Section != "conversations" || wake.Target.Item != fmt.Sprint(conv) {
		t.Fatalf("wake = %+v", wake)
	}
	if addr.Params["name"] != "Desk" || addr.Params["address"] != "203.0.113.9" || addr.Target.Section != "settings" || addr.Target.Item != "computers" {
		t.Fatalf("address = %+v", addr)
	}
	for _, it := range got {
		if len(it.Params) > 2 {
			t.Fatalf("a notice carries more than names: %+v", it.Params)
		}
	}
}

func TestANodeNoticeAboutAnotherPersonsComputerOrARemovedOneIsHidden(t *testing.T) {
	w := newWorld(t, true)
	other := w.node(w.owner.id, "Theirs")
	w.addNode(w.bob, notifications.KindNodeNewAddress, notifications.Ref{Node: other, Address: "203.0.113.9"}, "a")
	own := w.node(w.bob.id, "Mine")
	w.addNode(w.bob, notifications.KindNodeNewAddress, notifications.Ref{Node: own, Address: "203.0.113.10"}, "b")
	if _, err := w.db.Exec(`UPDATE nodes SET removed_at = 5 WHERE id = ?`, own); err != nil {
		t.Fatal(err)
	}
	got := w.inbox(w.bob, "").Notifications
	if len(got) != 2 {
		t.Fatalf("inbox = %+v", got)
	}
	for _, it := range got {
		if it.Kind != notifications.KindChanged || len(it.Params) != 0 || it.Target.Section != "home" {
			t.Fatalf("a hidden notice shows %+v", it)
		}
	}
}

func TestANewAddressNoticeIsNeverPushedToADeviceButAWakeNoticeIs(t *testing.T) {
	w := newWorld(t, true)
	device := w.newDevice("laptop")
	w.subscribe(w.bob, device)
	node := w.node(w.bob.id, "Desk")
	w.addNode(w.bob, notifications.KindNodeNewAddress, notifications.Ref{Node: node, Address: "203.0.113.9"}, "a")
	if n := w.count("push_deliveries", "1=1"); n != 0 {
		t.Fatalf("a new-address notice queued %d device pushes", n)
	}
	var conv int64
	if err := w.db.QueryRow(`INSERT INTO conversations (workspace_id, owner_id, agent_id, title) VALUES (?, ?, 42, 'Plan') RETURNING id`, w.ws, w.bob.id).Scan(&conv); err != nil {
		t.Fatal(err)
	}
	w.addNode(w.bob, notifications.KindNodeWake, notifications.Ref{Node: node, Conversation: conv}, "b")
	if n := w.count("push_deliveries", "1=1"); n != 1 {
		t.Fatalf("a wake notice queued %d device pushes, want 1", n)
	}
}
