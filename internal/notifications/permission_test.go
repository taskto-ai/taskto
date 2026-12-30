package notifications_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/notifications"
)

type questions struct {
	*conversations.Service
	waiting     []cliworker.PermissionRequest
	unavailable bool
}

func (q *questions) QuestionsRead(context.Context, int64, int64) ([]cliworker.PermissionRequest, bool, error) {
	return q.waiting, !q.unavailable, nil
}

func (w *world) waitingPermission() (*questions, int64) {
	w.t.Helper()
	var conv int64
	if err := w.db.QueryRow("INSERT INTO conversations(workspace_id,owner_id,agent_id,title) VALUES(?,?,42,'unpublished plans') RETURNING id", w.ws, w.bob.id).Scan(&conv); err != nil {
		w.t.Fatal(err)
	}
	if _, err := w.db.Exec("INSERT INTO conversation_members (conversation_id,user_id,role,added_by) VALUES (?,?,'viewer',?)", conv, w.owner.id, w.bob.id); err != nil {
		w.t.Fatal(err)
	}
	q := &questions{Service: conversations.New(w.db, nil), waiting: []cliworker.PermissionRequest{{ID: "question-one", Tool: "Bash", Input: "cat /private/example"}}}
	w.svc.SetPermissions(q)
	w.t.Cleanup(w.svc.WatchPermissions(w.bob.id, conv))
	return q, conv
}

func TestPermissionNoticeRechecksBeforeDelivery(t *testing.T) {
	for _, status := range []string{"waiting", "answered", "expired", "unavailable", "foreground"} {
		t.Run(status, func(t *testing.T) {
			w := newMailWorld(t)
			w.choose(w.bob, map[string]any{"kinds": map[string]string{notifications.KindPermission: "instant"}})
			phone := w.newDevice("phone")
			w.subscribe(w.bob, phone)
			q, conv := w.waitingPermission()
			for range 2 {
				if err := w.svc.CheckPermissions(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			if got := w.inbox(w.owner, ""); got.Unread != 0 {
				t.Fatal("viewer received a question")
			}
			if got := w.inbox(w.bob, ""); got.Unread != 1 || got.Notifications[0].Params["state"] != "waiting" || got.Notifications[0].Target.Item != fmt.Sprint(conv) {
				t.Fatalf("inbox %+v", got)
			}
			var ref, key string
			if err := w.db.QueryRow("SELECT ref,dedupe_key FROM notifications WHERE kind=?", notifications.KindPermission).Scan(&ref, &key); err != nil {
				t.Fatal(err)
			}
			for _, word := range []string{"question-one", "unpublished", "Bash", "private"} {
				if strings.Contains(ref+key, word) {
					t.Fatalf("stored %s", word)
				}
			}
			state := "waiting"
			switch status {
			case "answered":
				q.waiting = nil
				state = "closed"
			case "expired":
				past := time.Now().Add(-time.Minute)
				q.waiting[0].ExpiresAt = &past
				state = "closed"
			case "unavailable":
				q.waiting = nil
				q.unavailable = true
				state = "unknown"
			case "foreground":
				w.svc.Foreground(w.bob.id, conv, "one", true)
			}
			w.svc.DrainOnce(t.Context())
			w.svc.DrainEmailOnce(t.Context())
			if got := w.inbox(w.bob, "").Notifications[0].Params["state"]; got != state {
				t.Fatalf("state %s want %s", got, state)
			}
			pushes, _ := w.pushed(phone)
			mails := w.box.messages()
			if status != "waiting" {
				if len(pushes)+len(mails) != 0 {
					t.Fatal("sent a stale notice")
				}
				return
			}
			if len(pushes) != 1 || len(pushes[0]) != 2 || pushes[0]["kind"] != notifications.KindPermission || pushes[0]["id"] == nil {
				t.Fatalf("push %+v", pushes)
			}
			if len(mails) != 1 || mails[0].Subject != "Your agent needs permission" {
				t.Fatalf("mail %+v", mails)
			}
			for _, word := range []string{"question-one", "unpublished", "Bash", "private"} {
				if strings.Contains(mails[0].Text+mails[0].HTML, word) {
					t.Errorf("mail disclosed %s", word)
				}
			}
		})
	}
}

func TestForegroundExpiresAndAnotherQuestionGetsItsOwnNotice(t *testing.T) {
	w := newWorld(t, true)
	q, id := w.waitingPermission()
	check := func(want int) {
		t.Helper()
		if err := w.svc.CheckPermissions(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := len(w.inbox(w.bob, "").Notifications); got != want {
			t.Fatalf("%d notices want %d", got, want)
		}
	}
	w.svc.Foreground(w.bob.id, id, "one", true)
	w.svc.Foreground(w.bob.id, id, "two", true)
	w.svc.Foreground(w.bob.id, id, "one", false)
	check(0)
	w.later(26 * time.Second)
	check(1)
	q.waiting = append(q.waiting, cliworker.PermissionRequest{ID: "second"})
	check(2)
	check(2)
}
