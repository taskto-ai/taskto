package notifications_test

import (
	"context"
	"database/sql"
	"errors"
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
	deadlines   []time.Time
}

func (q *questions) QuestionsRead(ctx context.Context, _, _ int64) ([]cliworker.PermissionRequest, bool, error) {
	deadline, _ := ctx.Deadline()
	q.deadlines = append(q.deadlines, deadline)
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
				w.svc.Foreground(w.bob.id, conv, "one", 1, true)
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
	w.svc.Foreground(w.bob.id, id, "one", 1, true)
	w.svc.Foreground(w.bob.id, id, "two", 1, true)
	w.svc.Foreground(w.bob.id, id, "one", 2, false)
	check(0)
	w.later(26 * time.Second)
	check(1)
	q.waiting = append(q.waiting, cliworker.PermissionRequest{ID: "second"})
	check(2)
	check(2)
}

func TestHeldToolsDoNotHideAnOwnersPermissionQuestion(t *testing.T) {
	w := newWorld(t, true)
	q, id := w.waitingPermission()
	if _, err := w.db.Exec("UPDATE conversations SET tools_held=1 WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	if _, err := conversations.PrincipalOf(t.Context(), w.db, id); !errors.Is(err, conversations.ErrShared) {
		t.Fatalf("tool access changed: %v", err)
	}
	if _, _, err := q.PermissionOwner(t.Context(), w.db, w.owner.id, id); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("viewer passed the owner check: %v", err)
	}
	if err := w.svc.CheckPermissions(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := w.inbox(w.bob, ""); got.Unread != 1 || got.Notifications[0].Params["state"] != "waiting" {
		t.Fatalf("owner inbox %+v", got)
	}
	if _, err := w.db.Exec("UPDATE conversations SET archived_at=CURRENT_TIMESTAMP WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	if got := w.inbox(w.bob, "").Notifications[0]; got.Kind != notifications.KindChanged {
		t.Fatalf("archived question still visible: %+v", got)
	}
}

func TestPermissionMailRetriesAnIncompleteRead(t *testing.T) {
	for _, mode := range []string{"instant", "digest"} {
		t.Run(mode, func(t *testing.T) {
			w := newMailWorld(t)
			w.choose(w.bob, map[string]any{"kinds": map[string]string{notifications.KindPermission: mode, notifications.KindCardAssigned: "digest"}})
			q, _ := w.waitingPermission()
			if mode == "digest" {
				q.waiting = append(q.waiting, cliworker.PermissionRequest{ID: "second"}, cliworker.PermissionRequest{ID: "closed"})
			}
			if err := w.svc.CheckPermissions(t.Context()); err != nil {
				t.Fatal(err)
			}
			deliver := func() { w.svc.DrainEmailOnce(t.Context()) }
			if mode == "digest" {
				w.assign("Also waiting", w.bob)
				w.later(26 * time.Hour)
				deliver = func() { w.sched.RunDue(t.Context()) }
			}
			waiting := q.waiting
			q.waiting, q.unavailable = nil, true
			deliver()
			if len(w.box.messages()) != 0 || w.count("notification_email_ledger", "state='refused'") != 1 {
				t.Fatal("did not leave the unreadable question for retry")
			}
			q.waiting, q.unavailable, q.deadlines = waiting[:min(2, len(waiting))], false, nil
			w.later(2 * time.Hour)
			deliver()
			if len(q.deadlines) != 1 {
				t.Fatalf("checked one chat %d times", len(q.deadlines))
			}
			w.later(25 * time.Hour)
			deliver()
			msgs := w.box.messages()
			if len(msgs) != 1 || mode == "digest" && !strings.Contains(msgs[0].Text, "3 of your notifications") {
				t.Fatalf("messages after retry: %+v", msgs)
			}
		})
	}
}

func TestInboxSharesOneDeadlineAcrossPermissionReads(t *testing.T) {
	w := newMailWorld(t)
	w.assign("Also waiting", w.bob)
	q, _ := w.waitingPermission()
	var second int64
	if err := w.db.QueryRow("INSERT INTO conversations(workspace_id,owner_id,agent_id,title) VALUES(?,?,43,'another') RETURNING id", w.ws, w.bob.id).Scan(&second); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.svc.WatchPermissions(w.bob.id, second))
	if err := w.svc.CheckPermissions(t.Context()); err != nil {
		t.Fatal(err)
	}
	q.deadlines, q.waiting, q.unavailable = nil, nil, true
	items := w.inbox(w.bob, "").Notifications
	if len(items) != 3 || items[0].Params["state"] != "unknown" || items[1].Params["state"] != "unknown" || items[2].Kind != notifications.KindCardAssigned {
		t.Fatalf("inbox %+v", items)
	}
	if len(q.deadlines) != 2 || q.deadlines[0].IsZero() || !q.deadlines[0].Equal(q.deadlines[1]) {
		t.Fatalf("separate deadlines for one page: %v", q.deadlines)
	}
}

func TestForegroundIgnoresReportsThatArriveAfterTimeout(t *testing.T) {
	w := newWorld(t, true)
	_, id := w.waitingPermission()
	report := func(seq int64, visible bool) {
		w.svc.Foreground(w.bob.id, id, "one", seq, visible)
	}
	check := func(want int) {
		t.Helper()
		if err := w.svc.CheckPermissions(t.Context()); err != nil {
			t.Fatal(err)
		}
		if got := w.inbox(w.bob, "").Unread; got != want {
			t.Fatalf("unread %d, want %d", got, want)
		}
	}
	report(1, true)
	w.later(6 * time.Second)
	report(3, true)
	report(2, false)
	check(0)
	report(5, false)
	w.later(6 * time.Second)
	report(4, true)
	report(5, true)
	check(1)
}
