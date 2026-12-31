package notifications_test

import (
	"fmt"
	"maps"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/notifications"
)

func (w *world) insert(query string, args ...any) int64 {
	w.t.Helper()
	var id int64
	if err := w.db.QueryRow(query+" RETURNING id", args...).Scan(&id); err != nil {
		w.t.Fatal(err)
	}
	return id
}

func (w *world) exec(query string, args ...any) {
	w.t.Helper()
	if _, err := w.db.Exec(query, args...); err != nil {
		w.t.Fatal(err)
	}
}

type family struct{ parent, job, child int64 }

func (w *world) family(provider, question string) family {
	w.t.Helper()
	var f family
	f.parent = w.insert("INSERT INTO conversations(workspace_id,owner_id,agent_id,title) VALUES(?,?,51,'Launch plan')", w.ws, w.bob.id)
	delegation := w.insert("INSERT INTO conversation_delegations(parent_id,recorded,closed) VALUES(?,1,1)", f.parent)
	f.job = w.insert(`INSERT INTO conversation_children(parent_id,owner_id,workspace_id,parent_agent,request_key,fingerprint,space_id,generation,folder,title,prompt,provider,model,effort,state,delegation,waiting,question)
		VALUES(?,?,?,51,'k',x'00',1,1,'','private child','',?,'m','','running',?,?,?)`, f.parent, w.bob.id, w.ws, provider, delegation, question != "", question)
	f.child = w.insert("INSERT INTO conversations(workspace_id,owner_id,agent_id,title,origin,origin_kind) VALUES(?,?,52,'private child',?,'child')", w.ws, w.bob.id, fmt.Sprintf("child:%d", f.job))
	return f
}

func (w *world) checkPermissions() {
	w.t.Helper()
	if err := w.svc.CheckPermissions(w.t.Context()); err != nil {
		w.t.Fatal(err)
	}
}

func TestAChildsQuestionIsToldOnceAndOnlyWhileItWaits(t *testing.T) {
	for _, status := range []string{"waiting", "answered", "parent in front"} {
		t.Run(status, func(t *testing.T) {
			w := newMailWorld(t)
			w.choose(w.bob, map[string]any{"kinds": map[string]string{notifications.KindQuestion: "instant"}})
			phone := w.newDevice("phone")
			w.subscribe(w.bob, phone)
			q, _ := w.waitingPermission()
			q.waiting = nil
			w.svc.SetConversations(q.Service)
			f := w.family("script", `{"text":"Which secret colour?"}`)
			for range 2 {
				w.checkPermissions()
			}
			if got := w.inbox(w.owner, ""); got.Unread != 0 {
				t.Fatal("another person was told")
			}
			got := w.inbox(w.bob, "").Notifications
			if len(got) != 1 || got[0].Kind != notifications.KindQuestion || got[0].Params["state"] != "waiting" || got[0].Params["title"] != "Launch plan" || got[0].Target.Item != fmt.Sprint(f.parent) {
				t.Fatalf("inbox %+v", got)
			}
			switch status {
			case "answered":
				w.exec("UPDATE conversation_children SET waiting=0 WHERE id=?", f.job)
				if got := w.inbox(w.bob, "").Notifications[0].Params["state"]; got != "closed" {
					t.Fatalf("an answered question is %s", got)
				}
			case "parent in front":
				w.svc.Foreground(w.bob.id, f.parent, "one", 1, true)
			}
			w.svc.DrainOnce(t.Context())
			w.svc.DrainEmailOnce(t.Context())
			pushes, _ := w.pushed(phone)
			mails := w.box.messages()
			if status != "waiting" {
				if len(pushes)+len(mails) != 0 {
					t.Fatalf("sent a stale notice: %d pushes, %d mails", len(pushes), len(mails))
				}
				return
			}
			want := map[string]any{"kind": notifications.KindQuestion, "id": float64(got[0].ID)}
			if len(pushes) != 1 || !maps.Equal(pushes[0], want) {
				t.Fatalf("push %+v, want %+v", pushes, want)
			}
			if len(mails) != 1 || mails[0].Subject != "Your agent has a question for you" || strings.Contains(mails[0].Text+mails[0].HTML, "secret") || strings.Contains(mails[0].Text+mails[0].HTML, "Launch") {
				t.Fatalf("mail %+v", mails)
			}
		})
	}
}

func TestAChildsQuestionIsNotToldWhileItsParentIsInFront(t *testing.T) {
	w := newWorld(t, true)
	q, _ := w.waitingPermission()
	q.waiting = nil
	f := w.family("script", `{"text":"Which?"}`)
	w.svc.Foreground(w.bob.id, f.parent, "one", 1, true)
	w.checkPermissions()
	if got := w.inbox(w.bob, "").Unread; got != 0 {
		t.Fatalf("%d notices while the parent is in front", got)
	}
	w.svc.Foreground(w.bob.id, f.parent, "one", 2, false)
	w.checkPermissions()
	if got := w.inbox(w.bob, "").Unread; got != 1 {
		t.Fatalf("%d notices once it isn't", got)
	}
}

func TestAChildsPermissionRequestIsToldOfItsParent(t *testing.T) {
	w := newWorld(t, true)
	q, other := w.waitingPermission()
	w.svc.Foreground(w.bob.id, other, "one", 1, true)
	f := w.family("cli-claude", "")
	w.t.Cleanup(w.svc.WatchPermissions(w.bob.id, f.child))
	w.svc.Foreground(w.bob.id, f.parent, "two", 1, true)
	w.checkPermissions()
	if got := w.inbox(w.bob, "").Unread; got != 0 {
		t.Fatalf("%d notices while the parent shows the request", got)
	}
	w.svc.Foreground(w.bob.id, f.parent, "two", 2, false)
	w.checkPermissions()
	got := w.inbox(w.bob, "").Notifications
	if len(got) != 1 || got[0].Kind != notifications.KindPermission || got[0].Target.Item != fmt.Sprint(f.parent) {
		t.Fatalf("inbox %+v", got)
	}
	q.waiting = nil
	if got := w.inbox(w.bob, "").Notifications[0].Params["state"]; got != "closed" {
		t.Fatalf("an answered request is %s", got)
	}
}

func TestAPermissionRequestInAChildWhoseRoundEndedIsItsOwn(t *testing.T) {
	w := newWorld(t, true)
	_, other := w.waitingPermission()
	w.svc.Foreground(w.bob.id, other, "one", 1, true)
	f := w.family("cli-claude", "")
	w.exec("UPDATE conversation_children SET state='done' WHERE id=?", f.job)
	w.t.Cleanup(w.svc.WatchPermissions(w.bob.id, f.child))
	w.svc.Foreground(w.bob.id, f.parent, "two", 1, true)
	w.checkPermissions()
	got := w.inbox(w.bob, "").Notifications
	if len(got) != 1 || got[0].Kind != notifications.KindPermission || got[0].Target.Item != fmt.Sprint(f.child) {
		t.Fatalf("inbox %+v", got)
	}
}

func TestTheSummaryDoesNotCountAQuestionThatIsAnswered(t *testing.T) {
	for state, want := range map[string]string{"waiting": "2 of your notifications", "answered": "1 of your notifications"} {
		t.Run(state, func(t *testing.T) {
			w := newMailWorld(t)
			w.choose(w.bob, map[string]any{"kinds": map[string]string{notifications.KindQuestion: "digest", notifications.KindCardAssigned: "digest"}})
			q, _ := w.waitingPermission()
			q.waiting = nil
			w.svc.SetConversations(q.Service)
			f := w.family("script", `{"text":"Which?"}`)
			w.checkPermissions()
			w.assign("Also waiting", w.bob)
			if state == "answered" {
				w.exec("UPDATE conversation_children SET waiting=0 WHERE id=?", f.job)
			}
			w.later(26 * time.Hour)
			w.sched.RunDue(t.Context())
			if mails := w.box.messages(); len(mails) != 1 || !strings.Contains(mails[0].Text, want) {
				t.Fatalf("mails %+v, want %q", mails, want)
			}
		})
	}
}
