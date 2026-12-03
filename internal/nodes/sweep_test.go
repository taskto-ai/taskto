package nodes

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"taskto.ai/taskto/internal/schedule"
)

type sweepWorld struct {
	s     *Service
	d     *sql.DB
	sch   *schedule.Service
	start time.Time
	at    time.Time
}

func newSweepWorld(t *testing.T) *sweepWorld {
	t.Helper()
	s, d := setup(t)
	w := &sweepWorld{s: s, d: d, start: s.now()}
	w.at = w.start
	s.now = func() time.Time { return w.at }
	w.sch = schedule.New(d, nil, schedule.Options{Clock: func() time.Time { return w.at }})
	if err := s.Attach(w.sch); err != nil {
		t.Fatal(err)
	}
	return w
}

func (w *sweepWorld) advance(d time.Duration) { w.at = w.at.Add(d) }

func (w *sweepWorld) job(t *testing.T, user int64) schedule.Job {
	t.Helper()
	j, err := w.sch.Find(t.Context(), w.d, user, KindSweepPairings, sweepKey)
	if err != nil {
		t.Fatalf("job of user %d: %v", user, err)
	}
	return j
}

func (w *sweepWorld) jobs(t *testing.T, user int64) int {
	t.Helper()
	var n int
	if err := w.d.QueryRow(`SELECT count(*) FROM scheduled_jobs WHERE user_id=? AND kind=?`, user, string(KindSweepPairings)).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (w *sweepWorld) rows(t *testing.T, user int64) (codes, nodes int) {
	t.Helper()
	if err := w.d.QueryRow(`SELECT (SELECT count(*) FROM node_pairings WHERE user_id=?),(SELECT count(*) FROM nodes WHERE user_id=?)`, user, user).Scan(&codes, &nodes); err != nil {
		t.Fatal(err)
	}
	return codes, nodes
}

func (w *sweepWorld) insertCode(t *testing.T, user int64, expires time.Time) {
	t.Helper()
	mustExec(t, w.d, `INSERT INTO node_pairings(code_hash,user_id,identity,expires_at) VALUES(randomblob(32),?,(SELECT cli_identity FROM users WHERE id=?),?)`, user, user, expires.UnixMilli())
}

func (w *sweepWorld) insertPendingNode(t *testing.T, user int64, expires time.Time) {
	t.Helper()
	mustExec(t, w.d, `INSERT INTO nodes(user_id,identity,credential_hash,name,os,version,address,phrase,expires_at) VALUES(?,(SELECT cli_identity FROM users WHERE id=?),randomblob(32),'n','','','','a b c',?)`, user, user, expires.UnixMilli())
}

func TestCreatingACodeQueuesTheSweepAtTheLatestExpiry(t *testing.T) {
	w := newSweepWorld(t)
	first, err := w.s.Create(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if j := w.job(t, 1); !j.RunAt.Equal(first.ExpiresAt) || j.WorkspaceID != 1 || j.State != schedule.StatePending {
		t.Fatalf("job after the first code: %+v", j)
	}
	w.advance(time.Minute)
	second, err := w.s.Create(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if j := w.job(t, 1); !j.RunAt.Equal(second.ExpiresAt) || w.jobs(t, 1) != 1 {
		t.Fatalf("job after the second code: %+v, %d jobs", j, w.jobs(t, 1))
	}
	if w.jobs(t, 2) != 0 {
		t.Fatal("a job was queued for a person who made no code")
	}
}

func TestARefusedCodeLeavesTheSweepWhereItWas(t *testing.T) {
	w := newSweepWorld(t)
	var last NodePairing
	for range 3 {
		var err error
		if last, err = w.s.Create(t.Context(), 1); err != nil {
			t.Fatal(err)
		}
	}
	before := w.job(t, 1)
	w.advance(time.Minute)
	if _, err := w.s.Create(t.Context(), 1); !errors.Is(err, ErrPairingLimit) {
		t.Fatalf("fourth code: %v", err)
	}
	if after := w.job(t, 1); after.Revision != before.Revision || !after.RunAt.Equal(last.ExpiresAt) {
		t.Fatalf("a refused code moved the sweep: %+v then %+v", before, after)
	}
}

func TestRedeemingMovesTheSweepToThePendingNodesExpiry(t *testing.T) {
	w := newSweepWorld(t)
	p, err := w.s.Create(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	w.advance(5 * time.Minute)
	if _, err = w.s.Redeem(t.Context(), p.Code, Metadata{Name: "computer"}); err != nil {
		t.Fatal(err)
	}
	if j := w.job(t, 1); !j.RunAt.Equal(p.ExpiresAt.Add(5 * time.Minute)) {
		t.Fatalf("the sweep is at %v, the pending node expires at %v", j.RunAt, p.ExpiresAt.Add(5*time.Minute))
	}
}

func TestTheSweepRemovesExpiredCodesAndPendingNodesButNotConfirmedOnesOrAnotherPersons(t *testing.T) {
	w := newSweepWorld(t)
	kept := confirmed(t, w.s, 1, 1)
	if _, err := w.s.Create(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	p, err := w.s.Create(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = w.s.Redeem(t.Context(), p.Code, Metadata{Name: "pending"}); err != nil {
		t.Fatal(err)
	}
	w.insertCode(t, 2, w.start)
	w.insertPendingNode(t, 2, w.start)
	w.advance(11 * time.Minute)
	w.sch.RunDue(t.Context())
	if codes, nodes := w.rows(t, 1); codes != 0 || nodes != 1 {
		t.Fatalf("after the sweep: %d codes and %d nodes of the owner", codes, nodes)
	}
	var id int64
	if err = w.d.QueryRow(`SELECT id FROM nodes WHERE user_id=1`).Scan(&id); err != nil || id != kept.ID {
		t.Fatalf("the node left is %d, want the confirmed %d: %v", id, kept.ID, err)
	}
	if codes, nodes := w.rows(t, 2); codes != 1 || nodes != 1 {
		t.Fatalf("another person's rows: %d codes, %d nodes", codes, nodes)
	}
	if j := w.job(t, 1); j.State != schedule.StateDone {
		t.Fatalf("the finished sweep is %s", j.State)
	}
}

func TestASweepThatFindsLiveRowsKeepsThemAndQueuesItselfAgain(t *testing.T) {
	w := newSweepWorld(t)
	if _, err := w.s.Create(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	liveUntil := w.start.Add(30 * time.Minute)
	w.insertCode(t, 1, liveUntil)
	w.insertPendingNode(t, 1, liveUntil)
	w.advance(11 * time.Minute)
	w.sch.RunDue(t.Context())
	if codes, nodes := w.rows(t, 1); codes != 1 || nodes != 1 {
		t.Fatalf("live rows after the sweep: %d codes, %d nodes", codes, nodes)
	}
	if j := w.job(t, 1); j.State != schedule.StatePending || !j.RunAt.Equal(liveUntil) {
		t.Fatalf("the sweep was not queued for the live rows: %+v", j)
	}
	w.advance(20 * time.Minute)
	w.sch.RunDue(t.Context())
	if codes, nodes := w.rows(t, 1); codes != 0 || nodes != 0 {
		t.Fatalf("the rows outlived their expiry: %d codes, %d nodes", codes, nodes)
	}
}

func TestASweepWhoseClaimWasLostDeletesNothing(t *testing.T) {
	w := newSweepWorld(t)
	if _, err := w.s.Create(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	stale := w.job(t, 1)
	w.advance(time.Hour)
	if err := w.s.sweepJob(t.Context(), stale); err != nil {
		t.Fatal(err)
	}
	if codes, _ := w.rows(t, 1); codes != 1 {
		t.Fatal("a sweep without its claim deleted a row")
	}
}

func TestSweepingAgainIsHarmlessAndTheNextCodeQueuesANewSweep(t *testing.T) {
	w := newSweepWorld(t)
	if _, err := w.s.Create(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	w.advance(11 * time.Minute)
	w.sch.RunDue(t.Context())
	w.sch.RunDue(t.Context())
	if codes, nodes := w.rows(t, 1); codes != 0 || nodes != 0 {
		t.Fatalf("rows left: %d codes, %d nodes", codes, nodes)
	}
	if j := w.job(t, 1); j.State != schedule.StateDone {
		t.Fatalf("state %s", j.State)
	}
	p, err := w.s.Create(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if j := w.job(t, 1); j.State != schedule.StatePending || !j.RunAt.Equal(p.ExpiresAt) {
		t.Fatalf("the next code did not queue the sweep: %+v", j)
	}
}

func TestADisabledOwnersExpiredRowsAreStillSwept(t *testing.T) {
	w := newSweepWorld(t)
	if _, err := w.s.Create(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	mustExec(t, w.d, `UPDATE users SET disabled_at='2026-01-01T00:00:00Z' WHERE id=1`)
	w.advance(11 * time.Minute)
	w.sch.RunDue(t.Context())
	if codes, _ := w.rows(t, 1); codes != 0 {
		t.Fatal("a disabled person's expired code was kept")
	}
}

func TestReconcileQueuesOneSweepForEachPersonWhoHasRowsAndNoLiveJob(t *testing.T) {
	w := newSweepWorld(t)
	mustExec(t, w.d, `INSERT INTO users(id,email,name,password_hash) VALUES(3,'c@example.com','c','x'),(4,'d@example.com','d','x')`)
	mustExec(t, w.d, `INSERT INTO memberships(workspace_id,user_id,role) VALUES(1,3,'member')`)
	for _, user := range []int64{1, 2} {
		if _, err := w.s.Create(t.Context(), user); err != nil {
			t.Fatal(err)
		}
	}
	mustExec(t, w.d, `DELETE FROM memberships WHERE workspace_id=1 AND user_id=1`)
	if w.jobs(t, 1) != 0 {
		t.Fatal("leaving the workspace kept the job")
	}
	untouched := w.job(t, 2)
	w.insertCode(t, 4, w.start.Add(10*time.Minute))
	for range 2 {
		if err := w.s.Reconcile(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if j := w.job(t, 1); j.WorkspaceID != 3 || !j.RunAt.Equal(w.start.Add(10*time.Minute)) || w.jobs(t, 1) != 1 {
		t.Fatalf("the person who left one workspace: %+v", j)
	}
	if again := w.job(t, 2); again.ID != untouched.ID || again.Revision != untouched.Revision {
		t.Fatalf("a live job was rewritten: %+v then %+v", untouched, again)
	}
	if w.jobs(t, 3) != 0 {
		t.Fatal("a job was queued for a person with no rows")
	}
	if w.jobs(t, 4) != 0 {
		t.Fatal("a job was queued for a person with no workspace")
	}
}

func TestAPersonWithNoWorkspaceStillMakesACode(t *testing.T) {
	w := newSweepWorld(t)
	mustExec(t, w.d, `INSERT INTO users(id,email,name,password_hash) VALUES(3,'c@example.com','c','x')`)
	if _, err := w.s.Create(t.Context(), 3); err != nil {
		t.Fatal(err)
	}
	if w.jobs(t, 3) != 0 {
		t.Fatal("a job was queued with no workspace to own it")
	}
	if codes, _ := w.rows(t, 3); codes != 1 {
		t.Fatal("the code was not made")
	}
}

func TestAServiceWithNoSchedulerQueuesNothingAndStillWorks(t *testing.T) {
	s, d := setup(t)
	p, err := s.Create(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Redeem(t.Context(), p.Code, Metadata{Name: "computer"}); err != nil {
		t.Fatal(err)
	}
	if err = s.Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	var n int
	if err = d.QueryRow(`SELECT count(*) FROM scheduled_jobs`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("%d jobs: %v", n, err)
	}
}

func TestTheSweepKindCanBeAttachedOnlyOnce(t *testing.T) {
	w := newSweepWorld(t)
	if err := w.s.Attach(w.sch); !errors.Is(err, schedule.ErrInvalid) {
		t.Fatalf("second attach: %v", err)
	}
}

const sharedKind schedule.Kind = "test.shared"

func (w *sweepWorld) fillSharedPool(t *testing.T, user int64, n int) {
	t.Helper()
	for i := range n {
		job := schedule.Job{Kind: sharedKind, UserID: user, WorkspaceID: 1, DedupeKey: "fill" + string(rune('a'+i)), RunAt: w.start.Add(time.Hour)}
		if _, err := w.sch.Schedule(t.Context(), w.d, job); err != nil {
			t.Fatalf("filling the shared pool, job %d: %v", i, err)
		}
	}
}

func newSharedPoolWorld(t *testing.T) *sweepWorld {
	t.Helper()
	s, d := setup(t)
	w := &sweepWorld{s: s, d: d, start: s.now()}
	w.at = w.start
	s.now = func() time.Time { return w.at }
	w.sch = schedule.New(d, nil, schedule.Options{Clock: func() time.Time { return w.at }})
	if err := w.sch.RegisterServer(sharedKind, func(context.Context, schedule.Job) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if err := s.Attach(w.sch); err != nil {
		t.Fatal(err)
	}
	return w
}

func TestTheSweepIsQueuedWhenTheSharedServerPoolIsFull(t *testing.T) {
	w := newSharedPoolWorld(t)
	w.fillSharedPool(t, 1, schedule.MaxServerPerUser)
	if _, err := w.s.Create(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	if w.jobs(t, 1) != 1 {
		t.Fatal("a full shared pool left an expired code with no sweep")
	}
}

func TestTheSweepTakesNoSlotOfTheSharedServerPool(t *testing.T) {
	w := newSharedPoolWorld(t)
	w.fillSharedPool(t, 1, schedule.MaxServerPerUser-1)
	if _, err := w.s.Create(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	last := schedule.Job{Kind: sharedKind, UserID: 1, WorkspaceID: 1, DedupeKey: "last", RunAt: w.start.Add(time.Hour)}
	if _, err := w.sch.Schedule(t.Context(), w.d, last); err != nil {
		t.Fatalf("the sweep took the last slot of the shared pool: %v", err)
	}
}

func TestReconcileDoesNotRewriteASweepQueuedAfterItsScan(t *testing.T) {
	w := newSweepWorld(t)
	if _, err := w.s.Create(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	before := w.job(t, 1)
	if err := w.s.reconcileUser(t.Context(), 1); err != nil {
		t.Fatal(err)
	}
	if after := w.job(t, 1); after.Revision != before.Revision {
		t.Fatalf("a live sweep was rewritten: %+v then %+v", before, after)
	}
}
