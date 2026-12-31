package conversations

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/schedule"
)

const disableOwnerSQL = `UPDATE users SET disabled_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now') WHERE id = ?`

func (a *attemptEnv) jobsOf(kind schedule.Kind) int {
	a.t.Helper()
	return a.countRows(`SELECT COUNT(*) FROM scheduled_jobs WHERE kind = ?`, string(kind))
}

func (a *attemptEnv) rows() int {
	a.t.Helper()
	return a.countRows(`SELECT COUNT(*) FROM continue_attempts`)
}

func (a *attemptEnv) settledContinue() {
	a.t.Helper()
	a.replyLands()
	if rec := a.continueOnBackup(); rec.code != http.StatusAccepted {
		a.t.Fatalf("a continue answered %d %s, want 202", rec.code, rec.body)
	}
	waitFor(a.t, "the continue to settle", func() bool { return slices.Equal(a.states(), []string{attemptSettled}) })
}

func (a *attemptEnv) losingItsLeaseOnce() *schedule.Service {
	a.t.Helper()
	sch := schedule.New(a.db, access.New(a.db, nil), schedule.Options{Clock: a.clock.now})
	a.svc.sched = sch
	var once sync.Once
	handler := func(ctx context.Context, job schedule.Job) error {
		once.Do(func() {
			job.RunAt = job.RunAt.Add(time.Hour)
			job.Every = attemptEvery
			if _, err := sch.Reschedule(ctx, a.db, job); err != nil {
				a.t.Error(err)
			}
		})
		return a.svc.settleJob(ctx, job)
	}
	if err := sch.Register(KindSettleContinue, handler); err != nil {
		a.t.Fatal(err)
	}
	if err := sch.RegisterServer(KindExpireAttempt, a.svc.expireJob); err != nil {
		a.t.Fatal(err)
	}
	return sch
}

func (a *attemptEnv) finishThroughTheRequest() func() {
	return func() {
		ctx := a.t.Context()
		cur, found, err := a.svc.loadAttempt(ctx, a.attemptID())
		if err != nil || !found {
			a.t.Errorf("the attempt was not found: %v", err)
			return
		}
		for _, step := range [][2]string{{attemptPending, attemptAdmitted}, {attemptAdmitted, attemptSettled}} {
			if _, err := a.svc.transition(ctx, cur, step[0], step[1], 1, true); err != nil {
				a.t.Error(err)
			}
		}
	}
}

func TestACallbackThatLostItsLeaseWritesNothingForAnEndedAttemptAndItsReplacementRemovesTheRow(t *testing.T) {
	a := newAttemptEnv(t)
	a.admissionEndsAfterTheRuntimeReturns()
	a.pendingAttempt()
	first := a.attemptID()
	a.exec(`UPDATE continue_attempts SET state = 'refused', ended_at = ? WHERE id = ?`, a.clock.now().Add(-2*attemptRetention).UnixMilli(), first)
	sch := a.losingItsLeaseOnce()
	a.clock.advance(time.Minute)
	sch.RunDue(t.Context())
	if a.rows() != 1 {
		t.Fatal("a callback without its lease removed the attempt's row")
	}
	if n := a.countRows(`SELECT COUNT(*) FROM scheduled_jobs WHERE kind = ? AND state = 'pending'`, string(KindSettleContinue)); n != 1 {
		t.Fatalf("%d pending replacement jobs after a callback without its lease, want the one the replacement made", n)
	}
	a.clock.advance(2 * time.Hour)
	sch.RunDue(t.Context())
	if a.rows() != 0 || a.jobsOf(KindSettleContinue) != 0 {
		t.Fatalf("the replacement left %d rows and %d jobs, want none", a.rows(), a.jobsOf(KindSettleContinue))
	}
}

func TestAReplyFinishedThroughTheRequestWhileTheJobReadsItLeavesTheRowToItsExpiry(t *testing.T) {
	a := newAttemptEnv(t)
	a.admissionEndsAfterTheRuntimeReturns()
	a.pendingAttempt()
	var once sync.Once
	finish := a.finishThroughTheRequest()
	a.rt.mu.Lock()
	a.rt.onAttempt = func() { once.Do(finish) }
	a.rt.mu.Unlock()
	a.runJob()
	a.mustBe(attemptSettled)
	if a.jobsOf(KindSettleContinue) != 0 || a.jobsOf(KindExpireAttempt) != 1 {
		t.Fatalf("%d settling and %d expiry jobs after the request ended the attempt, want 0 and 1", a.jobsOf(KindSettleContinue), a.jobsOf(KindExpireAttempt))
	}
	a.clock.advance(attemptRetention + time.Minute)
	a.sch.RunDue(t.Context())
	if a.rows() != 0 || a.jobsOf(KindExpireAttempt) != 0 {
		t.Fatalf("%d rows and %d expiry jobs are left after the retention with no further continue", a.rows(), a.jobsOf(KindExpireAttempt))
	}
}

func TestAnExpiryJobOfAnotherUserNeverRemovesAnAttempt(t *testing.T) {
	a := newAttemptEnv(t)
	a.settledContinue()
	other := a.invite(a.owner, a.ws, "other@example.com")
	job := schedule.Job{Kind: KindExpireAttempt, UserID: other.id, WorkspaceID: a.ws, DedupeKey: a.attemptID(), RunAt: a.clock.now()}
	if _, err := a.sch.Schedule(t.Context(), a.db, job); err != nil {
		t.Fatal(err)
	}
	a.clock.advance(attemptRetention + time.Minute)
	a.exec(`DELETE FROM scheduled_jobs WHERE user_id = ?`, a.owner.id)
	a.sch.RunDue(t.Context())
	if a.rows() != 1 {
		t.Fatal("an expiry job of another person removed an attempt that is not theirs")
	}
	if a.jobsOf(KindExpireAttempt) != 0 {
		t.Fatal("an expiry job of another person was kept")
	}
}

func TestDisablingTheOwnerWhileTheJobReadsTheReplyMakesItWriteNothingUntilTheyAreEnabled(t *testing.T) {
	for name, tc := range map[string]struct {
		hook    func(*fakeRuntime, func())
		state   string
		touches int
	}{
		"during the attempt read": {func(rt *fakeRuntime, f func()) { rt.onAttempt = f }, attemptPending, 0},
		"during the usage read":   {func(rt *fakeRuntime, f func()) { rt.onEntries = f }, attemptAdmitted, 1},
	} {
		t.Run(name, func(t *testing.T) {
			a := newAttemptEnv(t)
			a.admissionEndsAfterTheRuntimeReturns()
			a.pendingAttempt()
			var once sync.Once
			a.rt.mu.Lock()
			tc.hook(a.rt, func() { once.Do(func() { a.exec(disableOwnerSQL, a.owner.id) }) })
			a.rt.mu.Unlock()
			a.runJob()
			a.mustBe(tc.state)
			if input, output := a.usage(); input != 0 || output != 0 {
				t.Fatalf("a job whose owner was disabled recorded %d input and %d output tokens", input, output)
			}
			if n := a.touches(); n != tc.touches {
				t.Fatalf("the conversation was marked updated %d times, want %d", n, tc.touches)
			}
			if n := a.countRows(`SELECT COUNT(*) FROM scheduled_jobs WHERE kind = ? AND state = 'pending' AND last_error IS NULL`, string(KindSettleContinue)); n != 1 {
				t.Fatal("the job of a disabled owner did not wait")
			}
			a.exec(`UPDATE users SET disabled_at = NULL WHERE id = ?`, a.owner.id)
			a.clock.advance(2 * time.Minute)
			a.sch.RunDue(t.Context())
			a.mustBe(attemptSettled)
			a.recordedOnce()
		})
	}
}

func TestAnEndedAttemptOfADisabledOwnerIsRemovedAfterItsRetentionWithNoFurtherContinue(t *testing.T) {
	a := newAttemptEnv(t)
	a.settledContinue()
	a.exec(disableOwnerSQL, a.owner.id)
	a.clock.advance(attemptRetention + time.Minute)
	a.sch.RunDue(t.Context())
	if a.rows() != 0 {
		t.Fatal("an ended attempt of a disabled owner outlived its retention")
	}
}

func TestAnEndedAttemptOfAnOwnerRemovedFromTheWorkspaceIsRemovedWithNoFurtherContinue(t *testing.T) {
	a := newAttemptEnv(t)
	a.settledContinue()
	a.ownerLeaves()
	a.clock.advance(6 * time.Hour)
	a.sch.RunDue(t.Context())
	if a.rows() != 0 {
		t.Fatal("an ended attempt of a removed owner outlived its retention")
	}
}

func TestALiveAttemptOfAnOwnerRemovedFromTheWorkspaceIsKeptInsideItsAge(t *testing.T) {
	a := newAttemptEnv(t)
	a.admissionEndsAfterTheRuntimeReturns()
	a.pendingAttempt()
	a.ownerLeaves()
	if a.rows() != 1 {
		t.Fatal("the removal of a member removed an attempt that is still live")
	}
}

func (a *attemptEnv) fillPool(kind schedule.Kind, n int) {
	a.t.Helper()
	tx, err := a.db.Begin()
	if err != nil {
		a.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	for i := range n {
		job := schedule.Job{Kind: kind, UserID: a.owner.id, WorkspaceID: a.ws, DedupeKey: "filler-" + string(rune('a'+i%26)) + string(rune('a'+i/26)), RunAt: a.clock.now().Add(24 * 365 * time.Hour)}
		if created, err := a.sch.Schedule(a.t.Context(), tx, job); err != nil || !created {
			a.t.Fatalf("filling the pool at %d: created %v, %v", i, created, err)
		}
	}
	if err := tx.Commit(); err != nil {
		a.t.Fatal(err)
	}
}

func TestAFinishedContinueLeavesTheOwnersSchedulerCapacityToTheNextOne(t *testing.T) {
	a := newAttemptEnv(t)
	if err := a.sch.Register("test.filler", func(context.Context, schedule.Job) error { return nil }); err != nil {
		t.Fatal(err)
	}
	a.fillPool("test.filler", schedule.MaxPerUser-1)
	a.settledContinue()
	a.replyLands()
	if rec := a.continueOnBackup(); rec.code != http.StatusAccepted {
		t.Fatalf("a second continue with one slot free answered %d %s, want 202", rec.code, rec.body)
	}
}

func TestAContinueThatEndsWhenTheExpiryPoolIsFullStillEndsAndIsSweptByTheNextContinue(t *testing.T) {
	a := newAttemptEnv(t)
	if err := a.sch.RegisterServer("test.server", func(context.Context, schedule.Job) error { return nil }); err != nil {
		t.Fatal(err)
	}
	a.fillPool("test.server", schedule.MaxServerPerUser)
	a.settledContinue()
	if a.jobsOf(KindExpireAttempt) != 0 {
		t.Fatal("an expiry job was made beyond the pool's bound")
	}
	a.clock.advance(attemptRetention + time.Minute)
	a.sweep()
	if n := a.countRows(`SELECT COUNT(*) FROM continue_attempts WHERE state = 'settled'`); n != 0 {
		t.Fatal("the next continue left an ended attempt past its retention")
	}
}

func (a *attemptEnv) endedAttemptOf(conv int64, id string) {
	a.t.Helper()
	a.exec(`INSERT INTO continue_attempts (id, conversation_id, after_entry, expect_revision, provider, model_id, admit_by, state, created_at, ended_at)
		VALUES (?, ?, 0, 0, 'p', 'm', 0, 'refused', 0, 0)`, id, conv)
}

func (a *attemptEnv) attemptOf(id string) int {
	a.t.Helper()
	return a.countRows(`SELECT COUNT(*) FROM continue_attempts WHERE id = ?`, id)
}

func TestAnOwnerWhoLeavesTakesOnlyTheirOwnEndedAttemptsOfThatWorkspace(t *testing.T) {
	a := newAttemptEnv(t)
	other := a.invite(a.owner, a.ws, "other@example.com")
	elsewhere := a.workspace(a.owner)
	others := other.create(a.ws, nil)
	ownElsewhere := a.owner.create(elsewhere, nil)
	own := a.owner.create(a.ws, nil)
	a.endedAttemptOf(others.ID, strings.Repeat("b", 32))
	a.endedAttemptOf(ownElsewhere.ID, strings.Repeat("c", 32))
	a.endedAttemptOf(own.ID, strings.Repeat("d", 32))
	a.ownerLeaves()
	if a.attemptOf(strings.Repeat("d", 32)) != 0 {
		t.Fatal("the leaving owner's ended attempt in the workspace they left was kept")
	}
	if a.attemptOf(strings.Repeat("b", 32)) != 1 {
		t.Fatal("another member's ended attempt was removed when the owner left")
	}
	if a.attemptOf(strings.Repeat("c", 32)) != 1 {
		t.Fatal("the owner's ended attempt in another workspace was removed when they left this one")
	}
}
