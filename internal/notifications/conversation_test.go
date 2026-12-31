package notifications_test

import (
	"context"
	"fmt"
	"testing"

	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/notifications"
)

func TestASharedConversationNotificationNamesItOnlyWhileItCanBeRead(t *testing.T) {
	w := newWorld(t, true)
	w.svc.SetConversations(conversations.New(w.db, nil))
	var conv int64
	if err := w.db.QueryRow(`INSERT INTO conversations (workspace_id, owner_id, agent_id, title) VALUES (?, ?, 41, 'Quarterly plan') RETURNING id`,
		w.ws, w.owner.id).Scan(&conv); err != nil {
		t.Fatal(err)
	}
	if _, err := w.db.Exec(`INSERT INTO conversation_members (conversation_id, user_id, role, added_by) VALUES (?, ?, 'viewer', ?)`,
		conv, w.bob.id, w.owner.id); err != nil {
		t.Fatal(err)
	}
	tx, err := w.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for _, who := range []*user{w.bob, w.mallory} {
		if err := notifications.Add(context.Background(), tx, notifications.Notice{UserID: who.id, WorkspaceID: w.ws,
			Kind: notifications.KindConversationShared, Ref: notifications.Ref{Conversation: conv}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	got := w.inbox(w.bob, "").Notifications
	if len(got) != 1 || got[0].Kind != notifications.KindConversationShared ||
		got[0].Params["title"] != "Quarterly plan" || got[0].Params["owner"] != "Owner" ||
		got[0].Target.Section != "conversations" || got[0].Target.Item != fmt.Sprint(conv) {
		t.Fatalf("inbox = %+v", got)
	}

	got = w.inbox(w.mallory, "").Notifications
	if len(got) != 1 || got[0].Kind != notifications.KindChanged || len(got[0].Params) != 0 || got[0].Target.Item != "" {
		t.Fatalf("a notification of a conversation that isn't shared with its recipient = %+v", got)
	}

	if _, err := w.db.Exec(`DELETE FROM conversation_members WHERE conversation_id = ? AND user_id = ?`, conv, w.bob.id); err != nil {
		t.Fatal(err)
	}
	got = w.inbox(w.bob, "").Notifications
	if len(got) != 1 || got[0].Kind != notifications.KindChanged || len(got[0].Params) != 0 {
		t.Fatalf("inbox after the share ended = %+v", got)
	}
}

func TestAConversationNotificationShowsNothingWithoutAReader(t *testing.T) {
	w := newWorld(t, true)
	tx, err := w.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := notifications.Add(context.Background(), tx, notifications.Notice{UserID: w.bob.id, WorkspaceID: w.ws,
		Kind: notifications.KindConversationShared, Ref: notifications.Ref{Conversation: 1}}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	got := w.inbox(w.bob, "").Notifications
	if len(got) != 1 || got[0].Kind != notifications.KindChanged {
		t.Fatalf("inbox = %+v", got)
	}
}

func TestAConversationMentionIsHiddenWhenAccessEnds(t *testing.T) {
	testConversationLink(t, notifications.KindConversationMention, "by")
}

func TestAConversationReminderLinksOnlyWhileReadable(t *testing.T) {
	testConversationLink(t, notifications.KindConversationReminder, "owner")
}

func testConversationLink(t *testing.T, kind, nameKey string) {
	t.Helper()
	w := newWorld(t, true)
	w.svc.SetConversations(conversations.New(w.db, nil))
	var conv int64
	if err := w.db.QueryRow(`INSERT INTO conversations (workspace_id, owner_id, agent_id, title) VALUES (?, ?, 42, 'Plan') RETURNING id`, w.ws, w.owner.id).Scan(&conv); err != nil {
		t.Fatal(err)
	}
	if _, err := w.db.Exec(`INSERT INTO conversation_members (conversation_id, user_id, role, added_by) VALUES (?, ?, 'viewer', ?)`, conv, w.bob.id, w.owner.id); err != nil {
		t.Fatal(err)
	}
	tx, err := w.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := notifications.Add(context.Background(), tx, notifications.Notice{UserID: w.bob.id, WorkspaceID: w.ws, Kind: kind, Ref: notifications.Ref{Conversation: conv, ConversationRuntime: 42, User: w.owner.id}, DedupeKey: "msg:42"}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	got := w.inbox(w.bob, "").Notifications
	if len(got) != 1 || got[0].Kind != kind || got[0].Params["title"] != "Plan" || got[0].Params[nameKey] != "Owner" || got[0].Target.Section != "conversations" || got[0].Target.Item != fmt.Sprint(conv) {
		t.Fatalf("inbox = %+v", got)
	}
	if _, err := w.db.Exec(`DELETE FROM conversation_members WHERE conversation_id = ? AND user_id = ?`, conv, w.bob.id); err != nil {
		t.Fatal(err)
	}
	got = w.inbox(w.bob, "").Notifications
	if len(got) != 1 || got[0].Kind != notifications.KindChanged || len(got[0].Params) != 0 || got[0].Target.Item != "" {
		t.Fatalf("inbox after unshare = %+v", got)
	}
	if _, err := w.db.Exec(`DROP TRIGGER conversations_keep_purged_id`); err != nil {
		t.Fatal(err)
	}
	if _, err := w.db.Exec(`DELETE FROM conversations WHERE id = ?`, conv); err != nil {
		t.Fatal(err)
	}
	if _, err := w.db.Exec(`INSERT INTO conversations (id, workspace_id, owner_id, agent_id, title) VALUES (?, ?, ?, 43, 'Replacement')`, conv, w.ws, w.owner.id); err != nil {
		t.Fatal(err)
	}
	if _, err := w.db.Exec(`INSERT INTO conversation_members (conversation_id, user_id, role, added_by) VALUES (?, ?, 'viewer', ?)`, conv, w.bob.id, w.owner.id); err != nil {
		t.Fatal(err)
	}
	got = w.inbox(w.bob, "").Notifications
	if len(got) != 1 || got[0].Kind != notifications.KindChanged || len(got[0].Params) != 0 || got[0].Target.Item != "" {
		t.Fatalf("inbox after conversation replacement = %+v", got)
	}
}

func TestRoutineNoticeIsOnlyRenderedForTheOwner(t *testing.T) {
	w := newWorld(t, true)
	var routine, run, conv int64
	if err := w.db.QueryRow(`INSERT INTO routines (workspace_id, owner_id, title, prompt, calendar, notify) VALUES (?, ?, 'Private routine', 'prompt', '{}', 'agent') RETURNING id`, w.ws, w.owner.id).Scan(&routine); err != nil {
		t.Fatal(err)
	}
	if err := w.db.QueryRow(`INSERT INTO conversations (workspace_id, owner_id, agent_id, title) VALUES (?, ?, 987, 'Run') RETURNING id`, w.ws, w.owner.id).Scan(&conv); err != nil {
		t.Fatal(err)
	}
	if err := w.db.QueryRow(`INSERT INTO routine_runs (routine_id, occurrence, state, conversation_id, note) VALUES (?, 'notice-test', 'done', ?, 'Private note') RETURNING id`, routine, conv).Scan(&run); err != nil {
		t.Fatal(err)
	}
	tx, err := w.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for _, who := range []*user{w.owner, w.bob} {
		if err := notifications.Add(context.Background(), tx, notifications.Notice{UserID: who.id, WorkspaceID: w.ws, Kind: notifications.KindRoutineFinished, Ref: notifications.Ref{Routine: routine, Run: run}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	own := w.inbox(w.owner, "").Notifications
	if len(own) != 1 || own[0].Kind != notifications.KindRoutineFinished || own[0].Params["title"] != "Private routine" || own[0].Params["note"] != "Private note" || own[0].Target.Item != fmt.Sprint(conv) {
		t.Fatalf("owner: %+v", own)
	}
	other := w.inbox(w.bob, "").Notifications
	if len(other) != 1 || other[0].Kind != notifications.KindChanged || len(other[0].Params) != 0 {
		t.Fatalf("other: %+v", other)
	}
	if _, err := w.db.Exec(`UPDATE conversations SET trashed_at = 1 WHERE id = ?`, conv); err != nil {
		t.Fatal(err)
	}
	own = w.inbox(w.owner, "").Notifications
	if len(own) != 1 || own[0].Kind != notifications.KindRoutineFinished || own[0].Target.Section != "home" || own[0].Target.Item != "" {
		t.Fatalf("trashed conversation: %+v", own)
	}
	if _, err := w.db.Exec(`UPDATE conversations SET trashed_at = NULL WHERE id = ?`, conv); err != nil {
		t.Fatal(err)
	}
	own = w.inbox(w.owner, "").Notifications
	if len(own) != 1 || own[0].Target.Item != fmt.Sprint(conv) {
		t.Fatalf("restored conversation: %+v", own)
	}
	if _, err := w.db.Exec(`DELETE FROM conversations WHERE id = ?`, conv); err != nil {
		t.Fatal(err)
	}
	own = w.inbox(w.owner, "").Notifications
	if own[0].Target.Section != "home" {
		t.Fatalf("deleted conversation: %+v", own)
	}
	if _, err := w.db.Exec(`DELETE FROM routines WHERE id = ?`, routine); err != nil {
		t.Fatal(err)
	}
	own = w.inbox(w.owner, "").Notifications
	if own[0].Kind != notifications.KindChanged {
		t.Fatalf("deleted routine: %+v", own)
	}
}

func TestNoteInboxAndPushRecheckAccessAndRuntime(t *testing.T) {
	for _, change := range []string{"none", "revoked", "replaced", "missing runtime"} {
		t.Run(change, func(t *testing.T) {
			w := newWorld(t, true)
			w.svc.SetConversations(conversations.New(w.db, nil))
			d := w.newDevice("phone")
			w.subscribe(w.bob, d)
			var conv int64
			if err := w.db.QueryRow(`INSERT INTO conversations (workspace_id, owner_id, agent_id, title) VALUES (?, ?, 42, 'Plan') RETURNING id`, w.ws, w.owner.id).Scan(&conv); err != nil {
				t.Fatal(err)
			}
			if _, err := w.db.Exec(`INSERT INTO conversation_members (conversation_id, user_id, role, added_by) VALUES (?, ?, 'viewer', ?)`, conv, w.bob.id, w.owner.id); err != nil {
				t.Fatal(err)
			}
			tx, err := w.db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			ref := notifications.Ref{Conversation: conv, ConversationRuntime: 42, User: w.owner.id}
			if change == "missing runtime" {
				ref.ConversationRuntime = 0
			}
			for range 2 {
				if err := notifications.Add(t.Context(), tx, notifications.Notice{UserID: w.bob.id, WorkspaceID: w.ws,
					Kind: notifications.KindConversationNote, Ref: ref, DedupeKey: "note:42:1"}); err != nil {
					t.Fatal(err)
				}
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			switch change {
			case "revoked":
				_, err = w.db.Exec(`DELETE FROM conversation_members WHERE conversation_id = ?`, conv)
			case "replaced":
				if _, err := w.db.Exec(`DROP TRIGGER conversations_keep_purged_id`); err != nil {
					t.Fatal(err)
				}
				if _, err := w.db.Exec(`DELETE FROM conversations WHERE id = ?`, conv); err != nil {
					t.Fatal(err)
				}
				if _, err := w.db.Exec(`INSERT INTO conversations (id, workspace_id, owner_id, agent_id, title) VALUES (?, ?, ?, 43, 'Replacement')`, conv, w.ws, w.owner.id); err != nil {
					t.Fatal(err)
				}
				_, err = w.db.Exec(`INSERT INTO conversation_members (conversation_id, user_id, role, added_by) VALUES (?, ?, 'viewer', ?)`, conv, w.bob.id, w.owner.id)
			}
			if err != nil {
				t.Fatal(err)
			}
			got := w.inbox(w.bob, "").Notifications
			if len(got) != 1 {
				t.Fatalf("got %d notices", len(got))
			}
			item := got[0]
			if change == "none" {
				if item.Kind != notifications.KindConversationNote || item.Target.Section != "conversations" || item.Target.Item != fmt.Sprint(conv) ||
					len(item.Params) != 2 || item.Params["title"] != "Plan" || item.Params["owner"] != "Owner" {
					t.Fatalf("inbox = %+v", item)
				}
			} else if item.Kind != notifications.KindChanged || len(item.Params) != 0 || item.Target.Section != "home" || item.Target.Item != "" {
				t.Fatalf("inbox disclosed an unavailable conversation: %+v", item)
			}
			w.svc.DrainOnce(t.Context())
			payloads, _ := w.pushed(d)
			if len(payloads) != 1 || len(payloads[0]) != 2 || payloads[0]["id"] != float64(item.ID) || payloads[0]["kind"] != item.Kind {
				t.Fatalf("unexpected push: %v", payloads)
			}
		})
	}
}

func TestAHeldPartsNoticeNamesTheConversationOnlyToItsOwnerWhileAChoiceWaits(t *testing.T) {
	w := newWorld(t, true)
	w.svc.SetConversations(conversations.New(w.db, nil))
	var conv int64
	if err := w.db.QueryRow(`INSERT INTO conversations (workspace_id, owner_id, agent_id, title, reader_hold_from) VALUES (?, ?, 41, 'Quarterly plan', 4) RETURNING id`,
		w.ws, w.owner.id).Scan(&conv); err != nil {
		t.Fatal(err)
	}
	if _, err := w.db.Exec(`INSERT INTO conversation_members (conversation_id, user_id, role, added_by) VALUES (?, ?, 'viewer', ?)`,
		conv, w.bob.id, w.owner.id); err != nil {
		t.Fatal(err)
	}
	tx, err := w.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for _, who := range []*user{w.owner, w.bob} {
		if err := notifications.Add(context.Background(), tx, notifications.Notice{UserID: who.id, WorkspaceID: w.ws,
			Kind: notifications.KindConversationHeldParts, Ref: notifications.Ref{Conversation: conv}}); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}

	got := w.inbox(w.owner, "").Notifications
	if len(got) != 1 || got[0].Kind != notifications.KindConversationHeldParts || got[0].Params["title"] != "Quarterly plan" ||
		len(got[0].Params) != 1 || got[0].Target.Section != "conversations" || got[0].Target.Item != fmt.Sprint(conv) {
		t.Fatalf("the owner's inbox = %+v", got)
	}
	got = w.inbox(w.bob, "").Notifications
	if len(got) != 1 || got[0].Kind != notifications.KindChanged || len(got[0].Params) != 0 || got[0].Target.Item != "" {
		t.Fatalf("a reader's notice of the owner's choice = %+v", got)
	}

	for name, undo := range map[string]string{
		"shown":     `UPDATE conversations SET reader_parts_shown_at = '2026-12-18T00:00:00.000Z' WHERE id = ?`,
		"unshared":  `DELETE FROM conversation_members WHERE conversation_id = ?`,
		"trashed":   `UPDATE conversations SET trashed_at = 1000 WHERE id = ?`,
		"cleared":   `UPDATE conversations SET reader_hold_from = NULL WHERE id = ?`,
		"unscanned": `UPDATE conversations SET owner_only_scan = 1 WHERE id = ?`,
	} {
		w.restoreHeld(conv)
		if _, err := w.db.Exec(undo, conv); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		got = w.inbox(w.owner, "").Notifications
		if len(got) != 1 || got[0].Kind != notifications.KindChanged || len(got[0].Params) != 0 {
			t.Fatalf("the owner's notice once the conversation is %s = %+v", name, got)
		}
	}
}

func (w *world) restoreHeld(conv int64) {
	w.t.Helper()
	if _, err := w.db.Exec(`UPDATE conversations SET reader_parts_shown_at = NULL, trashed_at = NULL, reader_hold_from = 4, owner_only_scan = 0 WHERE id = ?`, conv); err != nil {
		w.t.Fatal(err)
	}
	if _, err := w.db.Exec(`INSERT OR IGNORE INTO conversation_members (conversation_id, user_id, role, added_by) VALUES (?, ?, 'viewer', ?)`,
		conv, w.bob.id, w.owner.id); err != nil {
		w.t.Fatal(err)
	}
}
