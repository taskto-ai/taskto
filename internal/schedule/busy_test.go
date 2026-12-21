package schedule

import (
	"context"
	"database/sql"
	"testing"

	"taskto.ai/taskto/internal/db"
)

func (w *world) busyError() error {
	w.t.Helper()
	var path string
	if err := w.db.QueryRow(`SELECT file FROM pragma_database_list WHERE name = 'main'`).Scan(&path); err != nil {
		w.t.Fatal(err)
	}
	open := func() *sql.DB {
		d, err := sql.Open("sqlite", "file:"+path+"?_busy_timeout=1&_txlock=immediate")
		if err != nil {
			w.t.Fatal(err)
		}
		w.t.Cleanup(func() { _ = d.Close() })
		return d
	}
	holder, err := open().BeginTx(context.Background(), nil)
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = holder.Rollback() }()
	_, err = open().BeginTx(context.Background(), nil)
	if !db.IsBusy(err) {
		w.t.Fatalf("a second writer got %v, want a busy error", err)
	}
	return err
}

func TestABusyDatabaseIsRetriedAndNeverRecordedAsAFailure(t *testing.T) {
	w := newWorld(t)
	h := w.register(remind)
	busy := w.busyError()
	h.answer = func(call int, _ Job) error {
		if call <= 3*defaultMaxAttempts {
			return busy
		}
		return nil
	}
	w.schedule(w.job("busy", 0))
	for range 3 * defaultMaxAttempts {
		w.run()
		got := w.find(w.alice, "busy")
		if got.State != StatePending || got.Attempts != 0 {
			t.Fatalf("job after a busy try = %+v, want pending with no attempt used", got)
		}
		w.clock.advance(busyDelay)
	}
	w.run()
	got := w.find(w.alice, "busy")
	if got.State != StateDone || got.failedRuns != 0 {
		t.Fatalf("job = %+v after the database was free, want done", got)
	}
	if h.count() != 3*defaultMaxAttempts+1 {
		t.Fatalf("calls = %d, want %d", h.count(), 3*defaultMaxAttempts+1)
	}
}

func TestABusyRetryWaitsBeforeTheNextTry(t *testing.T) {
	w := newWorld(t)
	h := w.register(remind)
	busy := w.busyError()
	h.answer = func(call int, _ Job) error {
		if call == 1 {
			return busy
		}
		return nil
	}
	w.schedule(w.job("wait", 0))
	w.run()
	w.run()
	if h.count() != 1 {
		t.Fatalf("calls = %d, want the retry to wait", h.count())
	}
	w.clock.advance(busyDelay)
	w.run()
	if h.count() != 2 || w.find(w.alice, "wait").State != StateDone {
		t.Fatalf("calls = %d, job = %+v", h.count(), w.find(w.alice, "wait"))
	}
}

func TestAnErrorThatIsNotBusyStillCountsAsAnAttempt(t *testing.T) {
	w := newWorld(t)
	h := w.register(remind)
	h.answer = func(int, Job) error { return context.DeadlineExceeded }
	w.schedule(w.job("slow", 0))
	w.run()
	if got := w.find(w.alice, "slow"); got.Attempts != 1 {
		t.Fatalf("job = %+v, want its attempt counted", got)
	}
}
