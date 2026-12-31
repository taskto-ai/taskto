package notifications_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/notifications"
)

type turnAgent struct {
	conversations.Runtime
	found agentrt.Runs
	err   error
}

func (a *turnAgent) Runs(context.Context, int64, int64, int64) (agentrt.Runs, error) {
	return a.found, a.err
}

func (w *world) turnNotice(kind, result string) int64 {
	w.t.Helper()
	w.agent = &turnAgent{found: agentrt.Runs{Runs: []agentrt.SettledRun{{ID: 5, Status: "done", HandedOver: 3, End: 6}}}}
	w.svc.SetConversations(conversations.New(w.db, func(context.Context) (conversations.Runtime, error) { return w.agent, nil }))
	var conv int64
	if err := w.db.QueryRow("INSERT INTO conversations(workspace_id,owner_id,agent_id,title) VALUES(?,?,42,'unpublished plans') RETURNING id", w.ws, w.bob.id).Scan(&conv); err != nil {
		w.t.Fatal(err)
	}
	now := w.clock().UnixMilli()
	if _, err := w.db.Exec(`INSERT INTO conversation_run_notices (conversation_id, run_id, handled_at, ended_at, ran_ms, own, handed_over, goes_on, waiting_since)
		VALUES (?1, 5, ?2, ?2, 1, 1, CASE WHEN ?3 THEN 3 END, 0, CASE WHEN ?3 THEN ?2 END)`, conv, now, kind == notifications.KindConversationBrowser); err != nil {
		w.t.Fatal(err)
	}
	tx, err := w.db.Begin()
	if err != nil {
		w.t.Fatal(err)
	}
	if err := notifications.Add(w.t.Context(), tx, notifications.Notice{UserID: w.bob.id, WorkspaceID: w.ws, Kind: kind,
		Ref: notifications.Ref{Conversation: conv, ConversationRuntime: 42, Result: result, Run: 5}, DedupeKey: "1:5"}); err != nil {
		w.t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		w.t.Fatal(err)
	}
	return conv
}

func TestATurnsNoticeSaysOnlyHowItEnded(t *testing.T) {
	for _, tc := range []struct{ kind, result, pushed, subject string }{
		{notifications.KindConversationFinished, notifications.ResultFinished, "conversation_finished", "Your agent finished a long chat"},
		{notifications.KindConversationFinished, notifications.ResultFailed, "conversation_failed", "A long chat with your agent failed"},
		{notifications.KindConversationFinished, notifications.ResultStopped, "conversation_stopped", "A long chat with your agent stopped"},
		{notifications.KindConversationBrowser, "", "conversation_browser", "Your agent needs you in the browser"},
	} {
		for _, front := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s in front %v", tc.pushed, front), func(t *testing.T) {
				w := newMailWorld(t)
				w.choose(w.bob, map[string]any{"kinds": map[string]string{tc.kind: "instant"}})
				phone := w.newDevice("phone")
				w.subscribe(w.bob, phone)
				conv := w.turnNotice(tc.kind, tc.result)
				item := w.inbox(w.bob, "").Notifications[0]
				if item.Kind != tc.kind || len(item.Params) != 2 || item.Params["result"] != tc.result || item.Params["title"] != "unpublished plans" || item.Target.Item != fmt.Sprint(conv) {
					t.Fatalf("inbox %+v", item)
				}
				w.svc.Foreground(w.bob.id, conv, "tab", 1, front)
				w.svc.DrainOnce(t.Context())
				w.svc.DrainEmailOnce(t.Context())
				pushes, _ := w.pushed(phone)
				mails := w.box.messages()
				if front {
					if len(pushes)+len(mails) != 0 {
						t.Fatal("told while the chat is in front")
					}
					return
				}
				if len(pushes) != 1 || len(pushes[0]) != 2 || pushes[0]["kind"] != tc.pushed {
					t.Fatalf("push %+v", pushes)
				}
				if len(mails) != 1 || mails[0].Subject != tc.subject || strings.Contains(mails[0].Text+mails[0].HTML, "unpublished") {
					t.Fatalf("mail %+v", mails)
				}
			})
		}
	}
}

func TestATurnsNoticeIsNotMailedUntilChosen(t *testing.T) {
	w := newMailWorld(t)
	w.choose(w.bob, map[string]any{"kinds": map[string]string{notifications.KindPermission: "instant", notifications.KindRoutineFinished: "instant"}})
	w.turnNotice(notifications.KindConversationFinished, notifications.ResultFinished)
	w.later(time.Second)
	w.svc.DrainEmailOnce(t.Context())
	if len(w.box.messages()) != 0 {
		t.Fatal("mailed a kind nobody chose")
	}
}

func (w *world) answers(int64) {
	w.agent.found.Messages = []agentrt.RunMessage{{ID: 7, Author: w.bob.id}}
}

func (w *world) clock() time.Time { return time.Now().Add(w.skew) }

func (w *world) putAway(how string) {
	w.t.Helper()
	if _, err := w.db.Exec(how); err != nil {
		w.t.Fatal(err)
	}
}

func sinceThen() map[string]func(w *world, conv int64) {
	return map[string]func(w *world, conv int64){
		"answered": (*world).answers,
		"archived": func(w *world, _ int64) {
			w.putAway("UPDATE conversations SET archived_at = '2026-01-01T00:00:00.000Z'")
		},
		"trashed": func(w *world, _ int64) { w.putAway("UPDATE conversations SET trashed_at = 1") },
		"purged":  func(w *world, _ int64) { w.putAway("DELETE FROM conversations") },
		"signed off": func(w *world, _ int64) {
			w.putAway("UPDATE users SET disabled_at = '2026-01-01T00:00:00.000Z' WHERE email LIKE 'bob%'")
		},
		"left the workspace": func(w *world, _ int64) {
			w.putAway("DELETE FROM memberships WHERE user_id = (SELECT id FROM users WHERE email LIKE 'bob%')")
		},
		"suspended": func(w *world, _ int64) { w.suspendWorkspace() },
		"seen until it expired": func(w *world, conv int64) {
			w.svc.Foreground(w.bob.id, conv, "tab", 1, true)
			w.later(time.Minute)
			if err := w.svc.CheckPermissions(w.t.Context()); err != nil {
				w.t.Fatal(err)
			}
		},
		"looked at": func(w *world, conv int64) {
			w.svc.Foreground(w.bob.id, conv, "tab", 1, true)
			w.svc.Foreground(w.bob.id, conv, "tab", 2, false)
		},
	}
}

func TestWhatTheOwnerDidSinceHoldsBackAQueuedNotice(t *testing.T) {
	for _, kind := range []string{notifications.KindConversationFinished, notifications.KindConversationBrowser} {
		for name, act := range sinceThen() {
			for _, late := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s %s late %v", kind, name, late), func(t *testing.T) {
					w := newMailWorld(t)
					w.choose(w.bob, map[string]any{"kinds": map[string]string{kind: "instant"}})
					phone := w.newDevice("phone")
					w.subscribe(w.bob, phone)
					conv := w.turnNotice(kind, notifications.ResultFinished)
					if late {
						reached := false
						w.svc.BeforeSend(func() { reached = true; act(w, conv) })
						w.svc.DrainEmailOnce(t.Context())
						if !reached {
							t.Fatal("the mail was never about to go")
						}
					} else {
						act(w, conv)
						w.svc.DrainEmailOnce(t.Context())
					}
					w.svc.DrainOnce(t.Context())
					pushes, _ := w.pushed(phone)
					if len(pushes)+len(w.box.messages()) != 0 {
						t.Fatalf("%d pushes and %d mails", len(pushes), len(w.box.messages()))
					}
				})
			}
		}
	}
}

func TestASummaryCountsOnlyTurnsTheOwnerHasNotSeenTo(t *testing.T) {
	for name, act := range sinceThen() {
		for _, late := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s late %v", name, late), func(t *testing.T) {
				w := newMailWorld(t)
				w.choose(w.bob, map[string]any{"kinds": map[string]string{notifications.KindConversationFinished: "digest"}})
				conv := w.turnNotice(notifications.KindConversationFinished, notifications.ResultFinished)
				w.later(26 * time.Hour)
				reached := !late
				if late {
					w.svc.BeforeSend(func() { reached = true; act(w, conv) })
				} else {
					act(w, conv)
				}
				w.sched.RunDue(t.Context())
				if !reached || len(w.box.messages()) != 0 {
					t.Fatalf("reached %v, mails %+v", reached, w.box.messages())
				}
			})
		}
	}
	w := newMailWorld(t)
	w.choose(w.bob, map[string]any{"kinds": map[string]string{notifications.KindConversationFinished: "digest"}})
	w.turnNotice(notifications.KindConversationFinished, notifications.ResultFinished)
	w.later(26 * time.Hour)
	w.sched.RunDue(t.Context())
	if len(w.box.messages()) != 1 {
		t.Fatalf("%d summaries of a turn that is still news", len(w.box.messages()))
	}
}

func TestAHandOversNoticeSaysWhetherItWaits(t *testing.T) {
	w := newMailWorld(t)
	conv := w.turnNotice(notifications.KindConversationBrowser, "")
	if got := w.inbox(w.bob, "").Notifications[0].Params["state"]; got != "waiting" {
		t.Fatalf("state %q before the owner wrote", got)
	}
	if _, err := w.db.Exec("UPDATE conversation_run_notices SET closed_at = 1 WHERE conversation_id = ?", conv); err != nil {
		t.Fatal(err)
	}
	if got := w.inbox(w.bob, "").Notifications[0].Params["state"]; got != "closed" {
		t.Fatalf("state %q after the owner wrote", got)
	}
}

func (w *world) presence(conv int64) (front bool, until int64) {
	w.t.Helper()
	if err := w.db.QueryRow("SELECT in_front, front_until FROM conversation_run_state WHERE conversation_id = ?", conv).Scan(&front, &until); err != nil {
		w.t.Fatal(err)
	}
	return front, until
}

func (w *world) wantPresence(conv int64, front bool, until time.Time) {
	w.t.Helper()
	gotFront, got := w.presence(conv)
	if gotFront != front || until.IsZero() && got != 0 || !until.IsZero() && (got < until.UnixMilli()-500 || got > until.UnixMilli()+500) {
		w.t.Fatalf("in front %v until %d, want %v until %v", gotFront, got, front, until.UnixMilli())
	}
}

func TestWhenAChatWasLastInFrontIsKept(t *testing.T) {
	w := newMailWorld(t)
	conv := w.turnNotice(notifications.KindConversationFinished, notifications.ResultFinished)
	check := func() {
		t.Helper()
		if err := w.svc.CheckPermissions(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.db.Exec(`CREATE TABLE writes (n INTEGER); CREATE TRIGGER count_writes AFTER UPDATE ON conversation_run_state BEGIN INSERT INTO writes VALUES (1); END`); err != nil {
		t.Fatal(err)
	}
	w.svc.Foreground(w.bob.id, conv, "one", 1, true)
	w.wantPresence(conv, true, time.Time{})
	for seq := range int64(5) {
		w.later(10 * time.Second)
		w.svc.Foreground(w.bob.id, conv, "one", seq+2, true)
		check()
	}
	w.svc.Foreground(w.bob.id, conv, "two", 1, true)
	w.svc.Foreground(w.bob.id, conv, "one", 9, false)
	var writes int
	if err := w.db.QueryRow("SELECT count(*) FROM writes").Scan(&writes); err != nil || writes != 0 {
		t.Fatalf("%d writes while the chat stayed in front, %v", writes, err)
	}
	w.wantPresence(conv, true, time.Time{})

	w.later(10 * time.Second)
	left := w.clock()
	w.svc.Foreground(w.bob.id, conv, "two", 2, false)
	w.wantPresence(conv, false, left)
	w.later(time.Minute)
	check()
	w.wantPresence(conv, false, left)

	shown := w.clock()
	w.svc.Foreground(w.bob.id, conv, "three", 1, true)
	w.later(time.Minute)
	check()
	w.wantPresence(conv, false, shown.Add(25*time.Second))
}

func TestPresenceThatCouldNotBeWrittenIsWrittenLater(t *testing.T) {
	w := newMailWorld(t)
	conv := w.turnNotice(notifications.KindConversationFinished, notifications.ResultFinished)
	refuse := func(on bool) {
		t.Helper()
		query := "DROP TRIGGER refuse; DROP TRIGGER refuse_change"
		if on {
			query = `CREATE TRIGGER refuse BEFORE INSERT ON conversation_run_state BEGIN SELECT RAISE(ABORT, 'no'); END;
				CREATE TRIGGER refuse_change BEFORE UPDATE ON conversation_run_state BEGIN SELECT RAISE(ABORT, 'no'); END`
		}
		if _, err := w.db.Exec(query); err != nil {
			t.Fatal(err)
		}
	}
	refuse(true)
	w.svc.Foreground(w.bob.id, conv, "tab", 1, true)
	refuse(false)
	if err := w.svc.CheckPermissions(t.Context()); err != nil {
		t.Fatal(err)
	}
	w.wantPresence(conv, true, time.Time{})
	refuse(true)
	left := w.clock()
	w.svc.Foreground(w.bob.id, conv, "tab", 2, false)
	w.later(time.Hour)
	if err := w.svc.CheckPermissions(t.Context()); err == nil {
		t.Fatal("a refused write went unnoticed")
	}
	refuse(false)
	if err := w.svc.CheckPermissions(t.Context()); err != nil {
		t.Fatal(err)
	}
	w.wantPresence(conv, false, left)
}

func TestAChatInFrontWhenTheServerStoppedWasSeen(t *testing.T) {
	w := newMailWorld(t)
	conv := w.turnNotice(notifications.KindConversationFinished, notifications.ResultFinished)
	w.svc.Foreground(w.bob.id, conv, "tab", 1, true)
	again, err := notifications.New(t.Context(), w.db, access.New(w.db, nil), notifications.Options{Key: w.key, Now: func() time.Time { return w.clock().Add(time.Hour) }})
	if err != nil {
		t.Fatal(err)
	}
	again.Start(t.Context())()
	w.wantPresence(conv, false, w.clock().Add(time.Hour))
}

func TestPresenceIsKeptForTheOwnerOnly(t *testing.T) {
	w := newMailWorld(t)
	conv := w.turnNotice(notifications.KindConversationFinished, notifications.ResultFinished)
	w.svc.Foreground(w.mallory.id, conv, "tab", 1, true)
	var n int
	if err := w.db.QueryRow("SELECT count(*) FROM conversation_run_state").Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d records of somebody else's presence, %v", n, err)
	}
}

func TestATurnThatCannotBeCheckedIsTriedAgain(t *testing.T) {
	w := newMailWorld(t)
	kind := notifications.KindConversationFinished
	w.choose(w.bob, map[string]any{"kinds": map[string]string{kind: "instant"}})
	phone := w.newDevice("phone")
	w.subscribe(w.bob, phone)
	w.turnNotice(kind, notifications.ResultFinished)
	w.agent.err = errors.New("down")
	w.svc.DrainOnce(t.Context())
	w.svc.DrainEmailOnce(t.Context())
	if pushes, _ := w.pushed(phone); len(pushes)+len(w.box.messages()) != 0 {
		t.Fatal("told without asking the runtime")
	}
	w.agent.err = nil
	w.later(10 * time.Minute)
	w.svc.DrainOnce(t.Context())
	w.svc.DrainEmailOnce(t.Context())
	if pushes, _ := w.pushed(phone); len(pushes) != 1 || len(w.box.messages()) != 1 {
		t.Fatalf("%d pushes and %d mails after the runtime came back", len(pushes), len(w.box.messages()))
	}
}

func TestATurnsNoticeLosesItsTitleWithTheChat(t *testing.T) {
	w := newMailWorld(t)
	w.turnNotice(notifications.KindConversationFinished, notifications.ResultFinished)
	if _, err := w.db.Exec("UPDATE conversations SET trashed_at = 1"); err != nil {
		t.Fatal(err)
	}
	if item := w.inbox(w.bob, "").Notifications[0]; item.Kind != notifications.KindChanged || len(item.Params) != 0 {
		t.Fatalf("inbox %+v", item)
	}
}
