package schedule

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
)

type worker struct {
	s     *Service
	mu    sync.Mutex
	seen  map[string]int
	total int
}

func (w *world) newWorker(name string) *worker {
	w.t.Helper()
	k := &worker{s: New(w.db, w.access, Options{Clock: w.clock.now}), seen: map[string]int{}}
	if err := k.s.Register(remind, func(_ context.Context, j Job) error {
		k.mu.Lock()
		defer k.mu.Unlock()
		k.seen[j.DedupeKey]++
		k.total++
		return nil
	}); err != nil {
		w.t.Fatalf("%s: %v", name, err)
	}
	return k
}

func newPair(t *testing.T) *world {
	t.Helper()
	w := newWorld(t)
	w.register(remind)
	return w
}

func (w *world) ledger() {
	w.t.Helper()
	exec(w.t, w.db, `CREATE TABLE ledger (occurrence TEXT NOT NULL, who TEXT NOT NULL)`)
}

func (w *world) written() map[string]int {
	w.t.Helper()
	rows, err := w.db.Query(`SELECT occurrence FROM ledger`)
	if err != nil {
		w.t.Fatal(err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var o string
		if err := rows.Scan(&o); err != nil {
			w.t.Fatal(err)
		}
		out[o]++
	}
	if err := rows.Err(); err != nil {
		w.t.Fatal(err)
	}
	return out
}

func (w *world) writeUnderClaim(ctx context.Context, s *Service, j Job, who string) error {
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.Claim(ctx, tx, j); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO ledger (occurrence, who) VALUES (?, ?)`, j.Occurrence(), who); err != nil {
		return err
	}
	return tx.Commit()
}

func (w *world) state(key string) (state string, attempts int) {
	w.t.Helper()
	j := w.find(w.alice, key)
	return j.State, j.Attempts
}

func runTogether(fns ...func()) {
	var ready, done sync.WaitGroup
	start := make(chan struct{})
	for _, fn := range fns {
		ready.Add(1)
		done.Add(1)
		go func() {
			defer done.Done()
			ready.Done()
			<-start
			fn()
		}()
	}
	ready.Wait()
	close(start)
	done.Wait()
}

func TestTwoServicesOnOneDatabaseRunEachDueJobOnce(t *testing.T) {
	w := newPair(t)
	a, b := w.newWorker("a"), w.newWorker("b")
	const jobs = 24
	for i := range jobs {
		w.schedule(w.job(fmt.Sprintf("card:%d", i), 0))
	}
	runTogether(func() { a.s.RunDue(context.Background()) }, func() { b.s.RunDue(context.Background()) })

	if a.total+b.total != jobs {
		t.Fatalf("the two services ran %d + %d jobs, want %d in all", a.total, b.total, jobs)
	}
	for i := range jobs {
		key := fmt.Sprintf("card:%d", i)
		if n := a.seen[key] + b.seen[key]; n != 1 {
			t.Fatalf("%s ran %d times across two services", key, n)
		}
		if state, attempts := w.state(key); state != StateDone || attempts != 1 {
			t.Fatalf("%s = %s after %d tries", key, state, attempts)
		}
	}
}

func TestAStaleHoldersResultAndWriteAreDroppedWhileAnotherServiceStillHoldsTheLease(t *testing.T) {
	w := newPair(t)
	w.ledger()
	staleIn, staleRelease := make(chan Job, 1), make(chan struct{})
	var staleErr error
	a := New(w.db, w.access, Options{Clock: w.clock.now})
	if err := a.Register(remind, func(ctx context.Context, j Job) error {
		staleIn <- j
		<-staleRelease
		staleErr = w.writeUnderClaim(ctx, a, j, "a")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	currentIn, currentRelease := make(chan struct{}, 1), make(chan struct{})
	var currentErr error
	b := New(w.db, w.access, Options{Clock: w.clock.now})
	if err := b.Register(remind, func(ctx context.Context, j Job) error {
		currentIn <- struct{}{}
		<-currentRelease
		currentErr = w.writeUnderClaim(ctx, b, j, "b")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	w.schedule(w.job("card:7", 0))

	staleDone, currentDone := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(staleDone)
		a.RunDue(context.Background())
	}()
	first := <-staleIn
	w.clock.advance(defaultLease)
	go func() {
		defer close(currentDone)
		b.RunDue(context.Background())
	}()
	<-currentIn

	close(staleRelease)
	<-staleDone
	if !errors.Is(staleErr, ErrClaimLost) {
		t.Fatalf("the stale holder's guarded write = %v, want ErrClaimLost", staleErr)
	}
	if got := w.written(); len(got) != 0 {
		t.Fatalf("the stale holder wrote %v while another service held a live lease", got)
	}
	if j := w.find(w.alice, "card:7"); j.State != StateRunning || j.Attempts != 2 {
		t.Fatalf("job %+v: the stale holder's result changed a job another service still runs", j)
	}

	close(currentRelease)
	<-currentDone
	if currentErr != nil {
		t.Fatalf("the current holder's guarded write = %v", currentErr)
	}
	if got := w.written(); len(got) != 1 || got[first.Occurrence()] != 1 {
		t.Fatalf("the ledger is %v: a job wrote twice or not at all", got)
	}
	var who string
	if err := w.db.QueryRow(`SELECT who FROM ledger`).Scan(&who); err != nil || who != "b" {
		t.Fatalf("the write is %q's, %v; want the current holder's", who, err)
	}
	if state, attempts := w.state("card:7"); state != StateDone || attempts != 2 {
		t.Fatalf("job = %s after %d tries", state, attempts)
	}
}

func TestAStaleHoldersFailureDoesNotTouchAJobTheCurrentHolderStillRuns(t *testing.T) {
	w := newPair(t)
	staleIn, staleRelease := make(chan struct{}, 1), make(chan struct{})
	a := New(w.db, w.access, Options{Clock: w.clock.now})
	if err := a.Register(remind, func(context.Context, Job) error {
		staleIn <- struct{}{}
		<-staleRelease
		return errors.New("late failure")
	}); err != nil {
		t.Fatal(err)
	}
	currentIn, currentRelease := make(chan struct{}, 1), make(chan struct{})
	b := New(w.db, w.access, Options{Clock: w.clock.now})
	if err := b.Register(remind, func(context.Context, Job) error {
		currentIn <- struct{}{}
		<-currentRelease
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	w.schedule(w.job("card:7", 0))

	staleDone, currentDone := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(staleDone)
		a.RunDue(context.Background())
	}()
	<-staleIn
	w.clock.advance(defaultLease)
	go func() {
		defer close(currentDone)
		b.RunDue(context.Background())
	}()
	<-currentIn

	close(staleRelease)
	<-staleDone
	if j := w.find(w.alice, "card:7"); j.State != StateRunning || j.LastError != "" || j.Attempts != 2 {
		t.Fatalf("job %+v: a stale holder's failure changed a job another holder still runs", j)
	}
	close(currentRelease)
	<-currentDone
	if j := w.find(w.alice, "card:7"); j.State != StateDone || j.LastError != "" {
		t.Fatalf("job %+v: the current holder could not finish", j)
	}
}

func TestAJobWhoseOwnerLostAccessBetweenTheClaimAndTheWriteWritesNothing(t *testing.T) {
	w := newWorld(t)
	w.ledger()
	exec(t, w.db, `DROP TRIGGER space_members_drop_jobs`)
	exec(t, w.db, `DROP TRIGGER memberships_drop_jobs`)
	var got error
	var reached bool
	if err := w.s.Register(remind, func(ctx context.Context, j Job) error {
		reached = true
		exec(t, w.db, `DELETE FROM space_members WHERE space_id = ? AND user_id = ?`, w.team, w.alice)
		got = w.writeUnderClaim(ctx, w.s, j, "a")
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	j := w.job("team", 0)
	j.SpaceID = w.team
	w.schedule(j)
	w.run()
	if !reached {
		t.Fatal("the handler never ran")
	}
	if !errors.Is(got, ErrAccessLost) {
		t.Fatalf("the guarded write of an owner who lost the space = %v, want ErrAccessLost", got)
	}
	if n := len(w.written()); n != 0 {
		t.Fatalf("a job whose owner lost access wrote %d rows", n)
	}
}

func TestADeadWorkersJobIsTakenOnceByOneOfTwoServicesWithinALeaseAndAPoll(t *testing.T) {
	w := newPair(t)
	dead, live := w.newWorker("dead"), w.newWorker("live")
	w.schedule(w.job("card:7", 0))
	if _, ok, err := dead.s.claim(context.Background()); err != nil || !ok {
		t.Fatalf("claim = %v, %v", ok, err)
	}
	claimed := w.clock.now()

	for dead.total+live.total == 0 {
		w.clock.advance(defaultPoll)
		if w.clock.now().Sub(claimed) > defaultLease+defaultPoll {
			t.Fatalf("the job was not taken within a lease and a poll (%s)", defaultLease+defaultPoll)
		}
		runTogether(func() { dead.s.RunDue(context.Background()) }, func() { live.s.RunDue(context.Background()) })
	}
	if took := w.clock.now().Sub(claimed); took < defaultLease {
		t.Fatalf("the job was taken after %s, before its lease of %s ran out", took, defaultLease)
	}
	if dead.total+live.total != 1 {
		t.Fatalf("a job whose lease ran out ran %d times across two services", dead.total+live.total)
	}
	if state, attempts := w.state("card:7"); state != StateDone || attempts != 2 {
		t.Fatalf("job = %s after %d tries; the crash counts as one", state, attempts)
	}
}
