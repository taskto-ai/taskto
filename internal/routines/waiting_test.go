package routines

import (
	"context"
	"errors"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/notifications"
	"taskto.ai/taskto/internal/unattended"
)

type fakeWaits struct {
	wait Wait
	err  error
}

func (f *fakeWaits) RoutineWait(context.Context, int64, string) (Wait, error) { return f.wait, f.err }

func at(t *testing.T, text string) *time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, text)
	if err != nil {
		t.Fatal(err)
	}
	return &v
}

func (w *codingWorld) waits(r Routine) (*fakeWaits, unattended.Work) {
	w.t.Helper()
	w.asked = &fakeWaits{}
	w.svc.SetWaits(w.asked)
	return w.asked, w.claimedRun(r)
}

func (w *codingWorld) follow(turn unattended.Work) {
	w.t.Helper()
	if err := (turns{w.svc}).FollowWait(w.t.Context(), turn); err != nil {
		w.t.Fatal(err)
	}
}

func (w *codingWorld) shown(r Routine) Run {
	w.t.Helper()
	got, err := w.svc.Get(w.t.Context(), w.ws, w.bob, r.ID)
	if err != nil || got.LastRun == nil {
		w.t.Fatalf("routine = %+v, %v", got, err)
	}
	return *got.LastRun
}

func (w *codingWorld) later(when string) {
	w.t.Helper()
	w.at(when)
	w.runDue()
}

func TestARunWaitingForItsOwnerUsesNoneOfItsTime(t *testing.T) {
	w := newCodingWorld(t)
	r := w.active(nil)
	f, turn := w.waits(r)
	f.wait = Wait{Since: at(t, "2026-12-01T11:10:00Z"), Until: at(t, "2026-12-01T11:50:00Z")}
	w.at("2026-12-01T11:10:01Z")
	w.follow(turn)
	run := w.shown(r)
	if run.State != RunRunning || run.Waiting != WaitApproval || run.WaitingUntil == nil || *run.WaitingUntil != "2026-12-01T11:50:00.000Z" {
		t.Fatalf("run = %+v", run)
	}
	if worked := w.scalar(`SELECT worked_ms FROM routine_runs WHERE id = ?`, turn.Item); worked != 595_000 {
		t.Fatalf("worked = %d ms", worked)
	}
	w.later("2026-12-01T11:49:00Z")
	if run := w.shown(r); run.State != RunRunning {
		t.Fatalf("after 49 minutes, 39 of them waiting = %+v", run)
	}
	if n := w.scalar(`SELECT count(*) FROM notifications`); n != 0 {
		t.Fatalf("the routine sent %d notices of its own while it waited", n)
	}
	f.wait = Wait{Waited: 39 * time.Minute}
	w.later("2026-12-01T11:50:00Z")
	if run := w.shown(r); run.State != RunRunning || run.Waiting != "" || run.WaitingUntil != nil {
		t.Fatalf("after the answer = %+v", run)
	}
	w.later("2026-12-01T12:08:30Z")
	if run := w.shown(r); run.State != RunRunning {
		t.Fatalf("before 30 minutes of work = %+v", run)
	}
	w.later("2026-12-01T12:09:30Z")
	if run := w.shown(r); run.State != RunFailed || run.ErrorCode != string(apierr.CodeRoutineTimedOut) {
		t.Fatalf("after 30 minutes of work = %+v", run)
	}
}

func TestAnExpiredApprovalEndsTheRunAndIsNoFailureForTheBreaker(t *testing.T) {
	for name, settles := range map[string]bool{"the worker ended the turn": true, "the worker is away or lost the turn": false} {
		t.Run(name, func(t *testing.T) {
			w := newCodingWorld(t)
			r := w.active(nil)
			w.exec(`UPDATE routines SET failures_in_row = ? WHERE id = ?`, MaxFailuresInRow-1, r.ID)
			f, turn := w.waits(r)
			f.wait = Wait{Since: at(t, "2026-12-01T11:10:00Z"), Until: at(t, "2026-12-01T11:50:00Z")}
			w.later("2026-12-01T11:11:00Z")
			if settles {
				w.st.outcome = conversations.Outcome{Settled: true, Status: "done", Result: conversations.TurnApprovalExpired}
			} else {
				f.err = errors.New("away")
				w.later("2026-12-01T11:50:30Z")
				if run := w.shown(r); run.State != RunRunning || run.Waiting != WaitApproval {
					t.Fatalf("within the grace = %+v", run)
				}
			}
			w.later("2026-12-01T11:51:10Z")
			run := w.shown(r)
			if run.State != RunFailed || run.ErrorCode != string(apierr.CodeRoutineApprovalExpired) || run.Waiting != "" || run.WaitingUntil != nil {
				t.Fatalf("run = %+v", run)
			}
			if !w.owes(turn) {
				t.Fatal("the turn is not owed a stop")
			}
			if n := w.scalar(`SELECT failures_in_row FROM routines WHERE id = ? AND paused_at IS NULL`, r.ID); n != MaxFailuresInRow-1 {
				t.Fatalf("failures in a row = %d", n)
			}
			if n := w.scalar(`SELECT count(*) FROM notifications WHERE user_id = ? AND kind <> ?`, w.bob, notifications.KindRoutineFailed); n != 0 {
				t.Fatalf("%d other notices", n)
			}
		})
	}
}

func TestAWaitIsOnlyShownOnTheRunsOwnTurn(t *testing.T) {
	w := newCodingWorld(t)
	r := w.active(nil)
	f, turn := w.waits(r)
	f.wait = Wait{Since: at(t, "2026-12-01T11:10:00Z"), Until: at(t, "2026-12-01T11:50:00Z")}
	for _, other := range []func(*unattended.Work){
		func(o *unattended.Work) { o.Item = "999999" },
		func(o *unattended.Work) { o.User = w.ann },
	} {
		o := turn
		other(&o)
		w.follow(o)
	}
	if run := w.shown(r); run.Waiting != "" {
		t.Fatalf("run = %+v", run)
	}
}

func TestOnlyARunThatIsStillAllowedTakesAnAnswer(t *testing.T) {
	title := "Another"
	for name, tc := range map[string]struct {
		change func(*codingWorld, Routine, unattended.Work)
		want   error
	}{
		"open": {change: func(*codingWorld, Routine, unattended.Work) {}},
		"edited": {want: ErrRunOver, change: func(w *codingWorld, r Routine, _ unattended.Work) {
			if _, err := w.svc.Update(w.t.Context(), w.ws, w.bob, r.ID, Patch{Title: &title}); err != nil {
				w.t.Fatal(err)
			}
		}},
		"signed in again": {want: ErrAcceptance, change: func(w *codingWorld, _ Routine, _ unattended.Work) { w.login++ }},
		"its time used up before it asked": {want: ErrRunTimedOut, change: func(w *codingWorld, _ Routine, _ unattended.Work) {
			w.asked.wait = Wait{Since: at(w.t, "2026-12-01T11:30:06Z"), Until: at(w.t, "2026-12-01T12:10:00Z")}
			w.at("2026-12-01T11:30:07Z")
		}},
		"asked in time and answered late": {change: func(w *codingWorld, _ Routine, _ unattended.Work) {
			w.asked.wait = Wait{Since: at(w.t, "2026-12-01T11:29:00Z"), Until: at(w.t, "2026-12-01T12:09:00Z")}
			w.at("2026-12-01T12:08:00Z")
		}},
		"ended": {want: ErrRunOver, change: func(w *codingWorld, _ Routine, turn unattended.Work) {
			w.exec(`UPDATE routine_runs SET state = 'failed' WHERE id = ?`, turn.Item)
		}},
		"cut short": {want: ErrRunOver, change: func(w *codingWorld, _ Routine, turn unattended.Work) {
			w.exec(`UPDATE routine_runs SET error_code = 'routine_approval_expired' WHERE id = ?`, turn.Item)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newCodingWorld(t)
			r := w.active(nil)
			_, turn := w.waits(r)
			tc.change(w, r, turn)
			w.follow(turn)
			if err := w.allowed(turn); !errors.Is(err, tc.want) {
				t.Fatalf("an answer is allowed: %v", err)
			}
		})
	}
}

func TestAQuestionDoesNotSaveARunWhoseTimeIsUsedUp(t *testing.T) {
	w := newCodingWorld(t)
	r := w.active(nil)
	f, _ := w.waits(r)
	f.wait = Wait{Since: at(t, "2026-12-01T11:30:06Z"), Until: at(t, "2026-12-01T12:10:00Z")}
	w.later("2026-12-01T11:31:00Z")
	if run := w.shown(r); run.State != RunFailed || run.ErrorCode != string(apierr.CodeRoutineTimedOut) {
		t.Fatalf("run = %+v", run)
	}
}

func TestAnExpiredApprovalIsRememberedBeforeTheAgentSettles(t *testing.T) {
	w := newCodingWorld(t)
	r := w.active(nil)
	w.exec(`UPDATE routines SET failures_in_row = ? WHERE id = ?`, MaxFailuresInRow-1, r.ID)
	f, turn := w.waits(r)
	f.wait = Wait{Since: at(t, "2026-12-01T11:29:00Z"), Until: at(t, "2026-12-01T12:09:00Z")}
	w.later("2026-12-01T11:29:30Z")
	f.wait = Wait{Waited: 40 * time.Minute, Expired: true}
	w.st.stopErr = errors.New("away")
	w.later("2026-12-01T12:11:00Z")
	f.wait, f.err = Wait{}, errors.New("the worker forgot the turn")
	w.st.stopErr = nil
	w.later("2026-12-01T12:13:00Z")
	if run := w.shown(r); run.State != RunFailed || run.ErrorCode != string(apierr.CodeRoutineApprovalExpired) {
		t.Fatalf("run = %+v", run)
	}
	if n := w.scalar(`SELECT failures_in_row FROM routines WHERE id = ? AND paused_at IS NULL`, r.ID); n != MaxFailuresInRow-1 || !w.owes(turn) {
		t.Fatalf("failures in a row = %d, owed %v", n, w.owes(turn))
	}
}

func TestARestoreEndsARunThatWaitsForItsOwner(t *testing.T) {
	w := newCodingWorld(t)
	r := w.active(nil)
	f, _ := w.waits(r)
	f.wait = Wait{Since: at(t, "2026-12-01T11:10:00Z"), Until: at(t, "2026-12-01T11:50:00Z")}
	w.later("2026-12-01T11:11:00Z")
	if run := w.shown(r); run.Waiting != WaitApproval {
		t.Fatalf("run = %+v", run)
	}
	w.restored()
	if run := w.shown(r); run.State != RunFailed || run.ErrorCode != string(apierr.CodeRoutineEffectsUnknown) || run.Waiting != "" || run.WaitingUntil != nil {
		t.Fatalf("after the restore = %+v", run)
	}
}

func TestARestoreReadsABackupFromBeforeRunsWaited(t *testing.T) {
	w := newCodingWorld(t)
	w.exec(`ALTER TABLE routine_runs DROP COLUMN wait_reason`)
	w.restored()
}

func TestAnExpiredApprovalOwesItsStopWhenItIsRecorded(t *testing.T) {
	w := newCodingWorld(t)
	r := w.active(nil)
	f, turn := w.waits(r)
	f.wait = Wait{Waited: 40 * time.Minute, Expired: true}
	w.at("2026-12-01T11:41:00Z")
	w.follow(turn)
	if run := w.onlyRun(r.ID); run.state != RunRunning || run.code != string(apierr.CodeRoutineApprovalExpired) || !w.owes(turn) {
		t.Fatalf("run = %+v, owed %v", run, w.owes(turn))
	}
}

func TestATurnLostWhileItsRunWaitsHasUnknownEffects(t *testing.T) {
	for name, loses := range map[string]func(*codingWorld, unattended.Work){
		"its end is recorded":         (*codingWorld).losesTurn,
		"its end is not recorded yet": (*codingWorld).owesLostTurn,
	} {
		t.Run(name, func(t *testing.T) {
			w := newCodingWorld(t)
			r := w.active(nil)
			f, turn := w.waits(r)
			f.wait = Wait{Since: at(t, "2026-12-01T11:10:00Z"), Until: at(t, "2026-12-01T11:50:00Z")}
			w.later("2026-12-01T11:11:00Z")
			loses(w, turn)
			f.err = errors.New("the worker doesn't know the turn")
			w.later("2026-12-01T11:52:00Z")
			if run := w.shown(r); run.State != RunFailed || run.ErrorCode != string(apierr.CodeRoutineEffectsUnknown) {
				t.Fatalf("run = %+v", run)
			}
		})
	}
}

func TestAnAnswerSavedWhileTheRunIsFollowedKeepsItGoing(t *testing.T) {
	w := newCodingWorld(t)
	r := w.active(nil)
	f, _ := w.waits(r)
	f.wait = Wait{Since: at(t, "2026-12-01T11:10:00Z"), Until: at(t, "2026-12-01T11:50:00Z")}
	w.later("2026-12-01T11:11:00Z")
	f.wait = Wait{Waited: 41 * time.Minute}
	w.later("2026-12-01T11:52:00Z")
	if run := w.shown(r); run.State != RunRunning || run.Waiting != "" {
		t.Fatalf("run = %+v", run)
	}
}
