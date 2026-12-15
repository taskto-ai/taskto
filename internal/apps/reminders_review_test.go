package apps

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/schedule"
)

func (f *remindFX) moveTo(u *user, to access.Space) {
	f.e.t.Helper()
	cur := f.view(u, f.shared, f.app)
	expect(f.e.t, u.do(http.MethodPost, appPath(f.shared, f.app.ID, "/move"), map[string]any{"version": cur.Version, "space_id": to.ID}), http.StatusOK)
}

func (f *remindFX) fill(user *user, n int) {
	f.e.t.Helper()
	for i := range n {
		_, err := f.sch.Schedule(context.Background(), f.e.db, schedule.Job{
			Kind: KindRecordReminder, UserID: user.id, WorkspaceID: f.ws, SpaceID: f.shared.ID,
			DedupeKey: fmt.Sprintf("filler-%d", i), Payload: []byte(`{"app":0,"row":0,"name":"x"}`),
			RunAt: utc(2031, time.January, 5, 9, 0),
		})
		if err != nil {
			f.e.t.Fatalf("filler %d: %v", i, err)
		}
	}
}

func (f *remindFX) wantNoticesIn(u *user, space access.Space, n int) {
	f.e.t.Helper()
	refs := f.notices(u)
	if len(refs) != n {
		f.e.t.Fatalf("%d notices %v, want %d", len(refs), refs, n)
	}
	for _, ref := range refs {
		if !strings.Contains(ref, fmt.Sprintf(`"space":%d,`, space.ID)) {
			f.e.t.Fatalf("notice %s is not of space %d", ref, space.ID)
		}
	}
}

func TestAClaimedReminderIsToldOnceWhenTheAppMovesBeforeTheHandlerStarts(t *testing.T) {
	var other access.Space
	moved := false
	f := newRemindFXWith(t, func(f *remindFX, _ *schedule.Job) {
		if !moved {
			moved = true
			f.moveTo(f.alice, other)
		}
	}, Reminder{Name: "due", Date: "due", Title: "{{title}}"})
	other = f.e.createShared(f.owner, f.ws, "Elsewhere")
	f.e.addMember(f.owner, other, f.alice, access.RoleEditor)
	id := f.insert(f.alice, map[string]any{"title": "rent", "due": "2030-01-05"})

	f.run(utc(2030, time.January, 5, 9, 0))
	if !moved {
		t.Fatal("the app never moved")
	}
	f.wantNoticesIn(f.alice, other, 1)
	if j, ok := f.job(f.alice, id, "due"); !ok || j.SpaceID != other.ID || j.State != schedule.StateDone {
		t.Fatalf("job = %+v (found %v), want it done in the new space", j, ok)
	}
}

func TestAReminderAwaitingRetryIsNotToldTwiceWhenTheAppMoves(t *testing.T) {
	f := newRemindFXWith(t, nil, Reminder{Name: "due", Date: "due", Title: "{{title}}"})
	other := f.e.createShared(f.owner, f.ws, "Elsewhere")
	f.e.addMember(f.owner, other, f.alice, access.RoleEditor)
	id := f.insert(f.alice, map[string]any{"title": "rent", "due": "2030-01-05"})
	failed := false
	f.after = func(err error) error {
		if err == nil && !failed {
			failed = true
			return errors.New("the handler ran past its time limit")
		}
		return err
	}

	f.run(utc(2030, time.January, 5, 9, 0))
	if j, ok := f.job(f.alice, id, "due"); !ok || j.State != schedule.StatePending {
		t.Fatalf("job = %+v (found %v), want it pending a retry", j, ok)
	}
	before, _ := f.job(f.alice, id, "due")
	f.moveTo(f.alice, other)
	after, _ := f.job(f.alice, id, "due")
	if after.SpaceID != other.ID || after.Revision != before.Revision || after.State != schedule.StatePending {
		t.Fatalf("job before %+v, after %+v: want the same occurrence in the new space", before, after)
	}

	f.run(utc(2030, time.January, 5, 9, 1))
	if n := len(f.notices(f.alice)); n != 1 {
		t.Fatalf("%d notices, want the one occurrence told once", n)
	}
}

func TestAReminderAtATimeThatExistsAfterAHalfHourClockChangeKeepsItsTime(t *testing.T) {
	f := newRemindFX(t, Reminder{Name: "due", Date: "due", Time: "starts", Title: "{{title}}"})
	f.zone(f.alice, "Australia/Lord_Howe")
	id := f.insert(f.alice, map[string]any{"title": "rent", "due": "2030-10-06", "starts": "02:45"})
	f.wantJob(f.alice, id, "due", utc(2030, time.October, 5, 15, 45))
}

func TestACreatorWhoRegainsTheAppBeforeTheNewDateIsRemindedThen(t *testing.T) {
	f := newRemindFX(t, Reminder{Name: "due", Date: "due", Title: "{{title}}"})
	full := []access.AppRole{access.AppBuilder, access.AppPublisher, access.AppDataManager}
	f.mustSetRoles(f.alice, f.shared, f.app, grant(f.alice.id, full...), grant(f.mallory.id, access.AppDataManager))
	id := f.insert(f.alice, map[string]any{"title": "rent", "due": "2030-01-05"})
	f.mustSetRoles(f.alice, f.shared, f.app, grant(f.alice.id, access.AppBuilder), grant(f.mallory.id, access.AppDataManager))
	f.edit(f.mallory, id, map[string]any{"due": "2030-01-08"})
	f.wantNoJob(f.alice, id, "due")

	f.mustSetRoles(f.alice, f.shared, f.app, grant(f.alice.id, full...), grant(f.mallory.id, access.AppDataManager))
	f.resync()
	f.wantJob(f.alice, id, "due", utc(2030, time.January, 8, 9, 0))
	f.run(utc(2030, time.January, 8, 9, 0))
	if n := len(f.notices(f.alice)); n != 1 {
		t.Fatalf("%d notices, want 1", n)
	}
}

func TestACreatorWhoIsEnabledAgainBeforeTheNewDateIsRemindedThen(t *testing.T) {
	f := newRemindFX(t, Reminder{Name: "due", Date: "due", Title: "{{title}}"})
	f.mustSetRoles(f.alice, f.shared, f.app,
		grant(f.alice.id, access.AppBuilder, access.AppPublisher, access.AppDataManager),
		grant(f.mallory.id, access.AppDataManager))
	id := f.insert(f.alice, map[string]any{"title": "rent", "due": "2030-01-05"})
	member := fmt.Sprintf("/api/workspaces/%d/members/%d/", f.ws, f.alice.id)
	expect(t, f.owner.do(http.MethodPost, member+"disable", nil), http.StatusNoContent)
	f.edit(f.mallory, id, map[string]any{"due": "2030-01-08"})
	f.wantNoJob(f.alice, id, "due")

	expect(t, f.owner.do(http.MethodPost, member+"enable", nil), http.StatusNoContent)
	f.resync()
	f.wantJob(f.alice, id, "due", utc(2030, time.January, 8, 9, 0))
	f.run(utc(2030, time.January, 8, 9, 0))
	if n := len(f.notices(f.alice)); n != 1 {
		t.Fatalf("%d notices, want 1", n)
	}
}

func TestARemovedReminderDoesNotHoldTheSlotItsReplacementNeeds(t *testing.T) {
	t.Run("a release renames it", func(t *testing.T) {
		f := newRemindFX(t, Reminder{Name: "due", Date: "due", Title: "{{title}}"})
		id := f.insert(f.alice, map[string]any{"title": "rent", "due": "2030-01-05"})
		f.fill(f.alice, schedule.MaxPerUser-1)

		f.republish(remindDefinition(Reminder{Name: "later", Date: "due", Title: "{{title}}"}))
		f.wantJob(f.alice, id, "later", utc(2030, time.January, 5, 9, 0))
		f.wantNoJob(f.alice, id, "due")
	})
	t.Run("a release drops the last one", func(t *testing.T) {
		f := newRemindFX(t, Reminder{Name: "due", Date: "due", Title: "{{title}}"})
		id := f.insert(f.alice, map[string]any{"title": "rent", "due": "2030-01-05"})
		f.republish(remindDefinition())
		f.wantNoJob(f.alice, id, "due")
	})
	t.Run("another record's job and a job of no app are left alone", func(t *testing.T) {
		f := newRemindFX(t, Reminder{Name: "due", Date: "due", Title: "{{title}}"}, Reminder{Name: "second", Date: "due", Title: "{{title}}"})
		id := f.insert(f.alice, map[string]any{"title": "rent", "due": "2030-01-05"})
		other := f.insert(f.mallory, map[string]any{"title": "tax", "due": "2030-01-06"})
		f.fill(f.alice, 3)
		f.republish(remindDefinition(Reminder{Name: "second", Date: "due", Title: "{{title}}"}))
		f.wantNoJob(f.alice, id, "due")
		f.wantJob(f.alice, id, "second", utc(2030, time.January, 5, 9, 0))
		f.wantJob(f.mallory, other, "second", utc(2030, time.January, 6, 9, 0))
		if n, err := f.sch.Find(context.Background(), f.e.db, f.alice.id, KindRecordReminder, "filler-0"); err != nil || n.State != schedule.StatePending {
			t.Fatalf("a job that is not of this app = %+v, %v", n, err)
		}
	})
	t.Run("a release of one app leaves the jobs of another app alone", func(t *testing.T) {
		f := newRemindFX(t, Reminder{Name: "due", Date: "due", Title: "{{title}}"})
		idA := f.insert(f.alice, map[string]any{"title": "rent", "due": "2030-01-05"})

		rec := f.alice.do(http.MethodPost, appsPath(f.shared, ""), map[string]any{"name": "Bills", "definition": remindDefinition(Reminder{Name: "due", Date: "due", Title: "{{title}}"})})
		expect(t, rec, http.StatusCreated)
		appB := f.publish(f.alice, f.shared, decode[App](t, rec))
		if appB.ID == f.app.ID {
			t.Fatal("the second app has the first one's id")
		}
		expect(t, f.alice.do(http.MethodPost, appPath(f.shared, appB.ID, "/actions"), action(appB, "add", map[string]any{"title": "tax", "due": "2030-01-06"})), http.StatusOK)
		var idB int64
		if err := f.e.db.QueryRow(`SELECT max(id) FROM records WHERE collection_id = (SELECT id FROM record_collections WHERE app_id = ? AND name = 'records')`, appB.ID).Scan(&idB); err != nil {
			t.Fatal(err)
		}
		keyB := reminderKey(appB.ID, idB, "due")
		if keyB == reminderKey(f.app.ID, idA, "due") {
			t.Fatalf("both apps' jobs have the key %s", keyB)
		}
		if j, err := f.sch.Find(context.Background(), f.e.db, f.alice.id, KindRecordReminder, keyB); err != nil || !j.RunAt.Equal(utc(2030, time.January, 6, 9, 0)) {
			t.Fatalf("the second app's job = %+v, %v, want it at its record's date", j, err)
		}

		f.republish(remindDefinition(Reminder{Name: "later", Date: "due", Title: "{{title}}"}))
		f.wantNoJob(f.alice, idA, "due")
		f.wantJob(f.alice, idA, "later", utc(2030, time.January, 5, 9, 0))
		got, err := f.sch.Find(context.Background(), f.e.db, f.alice.id, KindRecordReminder, keyB)
		if err != nil {
			t.Fatalf("the second app's job after the first app's rename: %v", err)
		}
		if got.State != schedule.StatePending || !got.RunAt.Equal(utc(2030, time.January, 6, 9, 0)) {
			t.Fatalf("the second app's job changed: %+v", got)
		}
	})
}

func TestARetryAfterTheNoticeCommittedButBeforeTheJobSettledTellsOnce(t *testing.T) {
	runs := 0
	f := newRemindFXWith(t, func(*remindFX, *schedule.Job) { runs++ }, Reminder{Name: "due", Date: "due", Title: "{{title}}"})
	f.insert(f.alice, map[string]any{"title": "rent", "due": "2030-01-05"})
	ctx, stop := context.WithCancel(context.Background())
	f.after = func(err error) error {
		stop()
		return err
	}
	f.clock.set(utc(2030, time.January, 5, 9, 0))
	f.sch.RunDue(ctx)
	if n := len(f.notices(f.alice)); n != 1 {
		t.Fatalf("%d notices after the first try, want 1", n)
	}

	f.after = nil
	f.run(utc(2030, time.January, 5, 9, 5))
	if runs != 2 {
		t.Fatalf("the handler ran %d times, want the lease's expiry to run it again", runs)
	}
	if n := len(f.notices(f.alice)); n != 1 {
		t.Fatalf("%d notices after the second try, want the same occurrence told once", n)
	}
}

func TestARuleChangeFreesTheSlotsOfRemindersThatStopQualifyingBeforePlacingTheNewOnes(t *testing.T) {
	rule := func(status string) Reminder {
		return Reminder{Name: "due", Date: "due", Title: "{{title}}", Where: &Rule{Field: "status", Op: OpEq, Value: status}}
	}
	f := newRemindFX(t, rule("open"))
	first := f.insert(f.alice, map[string]any{"title": "a", "due": "2030-01-05", "status": "done"})
	second := f.insert(f.alice, map[string]any{"title": "b", "due": "2030-01-06", "status": "open"})
	f.wantNoJob(f.alice, first, "due")
	f.wantJob(f.alice, second, "due", utc(2030, time.January, 6, 9, 0))
	f.fill(f.alice, schedule.MaxPerUser-1)

	f.republish(remindDefinition(rule("done")))
	f.wantJob(f.alice, first, "due", utc(2030, time.January, 5, 9, 0))
	f.wantNoJob(f.alice, second, "due")
}

func TestTheTextOfAReminderIsReadInTheSpaceTheAppIsInNow(t *testing.T) {
	f := newRemindFX(t, Reminder{Name: "due", Date: "due", Title: "{{title}}"})
	other := f.e.createShared(f.owner, f.ws, "Elsewhere")
	f.e.addMember(f.owner, other, f.alice, access.RoleEditor)
	id := f.insert(f.alice, map[string]any{"title": "rent", "due": "2030-01-05"})
	f.run(utc(2030, time.January, 5, 9, 0))
	f.moveTo(f.alice, other)
	if got, ok := f.text(f.alice, id, "due"); !ok || got.Title != "rent" || got.Space != other.ID {
		t.Fatalf("text after the app moved to a space the creator reads = %+v, %v; want its title and the new space %d for the link", got, ok, other.ID)
	}

	f.sql(`DELETE FROM space_members WHERE space_id = ? AND user_id = ?`, other.ID, f.alice.id)
	if _, ok := f.text(f.alice, id, "due"); ok {
		t.Fatal("the text is shown after the app moved to a space the creator can't read")
	}
}

func TestTheTextOfAReminderIsNotShownOnceItsDateIsCleared(t *testing.T) {
	f := newRemindFX(t, Reminder{Name: "due", Date: "due", Title: "{{title}}"})
	id := f.insert(f.alice, map[string]any{"title": "rent", "due": "2030-01-05"})
	f.run(utc(2030, time.January, 5, 9, 0))
	if _, ok := f.text(f.alice, id, "due"); !ok {
		t.Fatal("the text of a delivered reminder with a past date is hidden")
	}
	f.sql(`UPDATE records SET data = json_remove(data, '$.due') WHERE id = ?`, id)
	if _, ok := f.text(f.alice, id, "due"); ok {
		t.Fatal("the text is shown after the date was cleared")
	}
}
