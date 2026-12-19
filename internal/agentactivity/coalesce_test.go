package agentactivity

import (
	"context"
	"math"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentpolicy"
)

func (w *world) denialRows() (rows, total int64) {
	w.t.Helper()
	if err := w.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(count), 0) FROM agent_activity_daily WHERE kind = 'denial'`).Scan(&rows, &total); err != nil {
		w.t.Fatal(err)
	}
	return rows, total
}

func TestCoalescedDenialsWriteNothingUntilFlushedAndThenOneRowPerCounter(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	svc := New(w.db).WithClock(func() time.Time { return today }).Coalescing()

	for range 500 {
		if err := svc.Denial(ctx, w.ws, w.bob, agentpolicy.ReasonModel); err != nil {
			t.Fatal(err)
		}
	}
	if err := svc.Denial(ctx, w.ws, w.cy, agentpolicy.ReasonModel); err != nil {
		t.Fatal(err)
	}
	if err := svc.Denial(ctx, w.ws, w.bob, agentpolicy.ReasonToolClass); err != nil {
		t.Fatal(err)
	}
	if rows, total := w.denialRows(); rows != 0 || total != 0 {
		t.Fatalf("before the flush: %d rows, %d counted, want none written", rows, total)
	}

	if err := svc.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if rows, total := w.denialRows(); rows != 3 || total != 502 {
		t.Fatalf("after the flush: %d rows, %d counted, want 3 rows and 502", rows, total)
	}

	if err := svc.Denial(ctx, w.ws, w.bob, agentpolicy.ReasonModel); err != nil {
		t.Fatal(err)
	}
	if err := svc.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if err := svc.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if rows, total := w.denialRows(); rows != 3 || total != 503 {
		t.Fatalf("after a second flush: %d rows, %d counted, want 3 rows and 503", rows, total)
	}
}

func TestCoalescedDenialsKeepTheDayTheyHappenedOn(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	now := today
	svc := New(w.db).WithClock(func() time.Time { return now }).Coalescing()

	if err := svc.Denial(ctx, w.ws, w.bob, agentpolicy.ReasonModel); err != nil {
		t.Fatal(err)
	}
	now = today.AddDate(0, 0, 1)
	if err := svc.Denial(ctx, w.ws, w.bob, agentpolicy.ReasonModel); err != nil {
		t.Fatal(err)
	}
	if err := svc.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	var days int64
	if err := w.db.QueryRow(`SELECT COUNT(DISTINCT day) FROM agent_activity_daily WHERE kind = 'denial'`).Scan(&days); err != nil {
		t.Fatal(err)
	}
	if days != 2 {
		t.Fatalf("%d days, want 2", days)
	}
}

func TestCoalescedDenialsStillRefuseWhatAnImmediateOneRefuses(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	svc := New(w.db).Coalescing()
	if err := svc.Denial(ctx, w.ws, w.bob, agentpolicy.Reason("a prompt someone typed")); err == nil {
		t.Fatal("an unknown rule was kept")
	}
	if err := svc.Denial(ctx, w.ws, 0, agentpolicy.ReasonModel); err == nil {
		t.Fatal("a denial of nobody was kept")
	}
	if err := svc.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if rows, _ := w.denialRows(); rows != 0 {
		t.Fatalf("%d rows written", rows)
	}
}

func TestAFailedFlushKeepsTheCountsForTheNextOne(t *testing.T) {
	w := newWorld(t)
	svc := New(w.db).WithClock(func() time.Time { return today }).Coalescing()
	for range 3 {
		if err := svc.Denial(context.Background(), w.ws, w.bob, agentpolicy.ReasonModel); err != nil {
			t.Fatal(err)
		}
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if err := svc.Flush(cancelled); err == nil {
		t.Fatal("a flush with an ended context succeeded")
	}
	if err := svc.Denial(context.Background(), w.ws, w.bob, agentpolicy.ReasonModel); err != nil {
		t.Fatal(err)
	}
	if err := svc.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, total := w.denialRows(); total != 4 {
		t.Fatalf("%d counted, want 4", total)
	}
}

func TestACoalescedCounterSaturatesLikeAnImmediateOne(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.exec(`INSERT INTO agent_activity_daily (user_id, workspace_id, day, kind, name, count) VALUES (?, ?, ?, 'denial', ?, ?)`,
		w.bob, w.ws, today.Format(dayFormat), string(agentpolicy.ReasonModel), int64(math.MaxInt64)-1)
	svc := New(w.db).WithClock(func() time.Time { return today }).Coalescing()
	for range 5 {
		if err := svc.Denial(ctx, w.ws, w.bob, agentpolicy.ReasonModel); err != nil {
			t.Fatal(err)
		}
	}
	if err := svc.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if _, total := w.denialRows(); total != math.MaxInt64 {
		t.Fatalf("%d counted, want the cap", total)
	}
}

func TestFlushEverySavesOnATickAndOnceMoreWhenItIsStopped(t *testing.T) {
	w := newWorld(t)
	svc := New(w.db).WithClock(func() time.Time { return today }).Coalescing()
	ctx, stop := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		svc.FlushEvery(ctx, 10*time.Millisecond)
	}()

	if err := svc.Denial(ctx, w.ws, w.bob, agentpolicy.ReasonModel); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, total := w.denialRows(); total == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the tick never saved the count")
		}
		time.Sleep(5 * time.Millisecond)
	}

	svc.mu.Lock()
	svc.pending[counterKey{user: w.bob, workspace: w.ws, day: today.Format(dayFormat), kind: kindDenial, name: string(agentpolicy.ReasonToolClass)}] = 2
	svc.mu.Unlock()
	stop()
	<-done
	if rows, total := w.denialRows(); rows != 2 || total != 3 {
		t.Fatalf("after stopping: %d rows, %d counted, want 2 rows and 3", rows, total)
	}
}
