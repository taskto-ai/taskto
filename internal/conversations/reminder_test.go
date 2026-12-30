package conversations

import (
	"fmt"
	"testing"
	"time"
)

func TestReminderIsPersonalAndOverdueAfterRestart(t *testing.T) {
	a := newAttemptEnv(t)
	viewer := a.invite(a.owner, a.ws, "viewer@example.com")
	other := a.invite(a.owner, a.ws, "other@example.com")
	a.shareWith(a.owner, a.ws, a.c.ID, viewer)
	url := path(a.ws, fmt.Sprintf("/%d/reminder", a.c.ID))
	due := a.clock.now().Add(2 * time.Hour).Truncate(time.Second)
	req := Reminder{At: due.In(time.FixedZone("local", 19800)).Format(time.RFC3339)}
	other.expect(404, "PUT", url, req)
	other.expect(404, "GET", url, nil)
	other.expect(404, "DELETE", url, nil)
	viewer.expect(400, "PUT", url, Reminder{At: "2030-01-01T11:00"})
	viewer.expect(400, "PUT", url, Reminder{At: "2001-01-01T11:00:00Z"})
	viewer.expect(200, "PUT", url, Reminder{At: due.Add(-time.Hour).Format(time.RFC3339)})
	viewer.expect(200, "PUT", url, req)
	if got := decode[Reminder](t, viewer.expect(200, "GET", url, nil)); got.At != due.UTC().Format(time.RFC3339) {
		t.Fatal(got)
	}
	if got := decode[Reminder](t, a.owner.expect(200, "GET", url, nil)); got.At != "" {
		t.Fatal("owner saw reader's reminder")
	}
	a.owner.expect(200, "PUT", url, req)
	a.owner.expect(204, "DELETE", url, nil)
	if a.jobsOf(KindReminder) != 1 {
		t.Fatal("cancel reached another user")
	}
	a.clock.advance(90 * time.Minute)
	a.sch.RunDue(t.Context())
	if a.count("SELECT count(*) FROM notifications WHERE kind='conversation_reminder'") != 0 {
		t.Fatal("early notification")
	}
	a.clock.advance(time.Hour)
	_, sch := a.restart()
	sch.RunDue(t.Context())
	sch.RunDue(t.Context())
	if a.count(`SELECT count(*) FROM notifications WHERE kind='conversation_reminder' AND user_id=? AND json_extract(ref,'$.conversation')=? AND json_extract(ref,'$.conversation_runtime')=?`, viewer.id, a.c.ID, a.agent) != 1 || a.count("SELECT count(*) FROM notifications WHERE kind='conversation_reminder'") != 1 {
		t.Fatal("wrong notification")
	}
	if len(a.rt.inputs[a.agent]) != 0 {
		t.Fatal("reminder ran a turn")
	}
}

func TestRemindersEndWithAccessAndTrash(t *testing.T) {
	for _, change := range []string{"trash", "unshare", "disable", "lost at delivery", "delete"} {
		t.Run(change, func(t *testing.T) {
			a := newAttemptEnv(t)
			base := trashPath(a.ws, a.c.ID)
			who := a.owner
			if change != "trash" && change != "delete" {
				who = a.invite(a.owner, a.ws, "viewer@example.com")
				a.shareWith(a.owner, a.ws, a.c.ID, who)
			}
			who.expect(200, "PUT", base+"/reminder", Reminder{At: a.clock.now().Add(time.Hour).Format(time.RFC3339)})
			switch change {
			case "trash":
				a.owner.expect(204, "POST", base+"/trash", map[string]any{})
			case "delete":
				if _, err := a.db.Exec("DELETE FROM conversations WHERE id=?", a.c.ID); err != nil {
					t.Fatal(err)
				}
			case "disable":
				if _, err := a.db.Exec("UPDATE users SET disabled_at='now' WHERE id=?", who.id); err != nil {
					t.Fatal(err)
				}
			default:
				if change == "lost at delivery" {
					if _, err := a.db.Exec("DROP TRIGGER drop_reminders_on_unshare"); err != nil {
						t.Fatal(err)
					}
				}
				a.owner.expect(204, "DELETE", fmt.Sprintf("%s/members/%d", base, who.id), nil)
			}
			if change != "lost at delivery" && a.jobsOf(KindReminder) != 0 {
				t.Fatal("stale job")
			}
			a.clock.advance(2 * time.Hour)
			a.sch.RunDue(t.Context())
			if a.count("SELECT count(*) FROM notifications WHERE kind='conversation_reminder'") != 0 {
				t.Fatal("delivered after access ended")
			}
		})
	}
}
