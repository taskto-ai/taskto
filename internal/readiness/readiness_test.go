package readiness

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"
)

type clock struct{ at time.Time }

func (c *clock) now() time.Time { return c.at }

func TestTrackerIsReadyOnlyAfterEveryTaskFinished(t *testing.T) {
	c := &clock{at: time.Unix(1000, 0)}
	tr := New(c.now, StartTasks()...)
	if got := tr.Status(); got.Ready || !reflect.DeepEqual(got.Warming, StartTasks()) || len(got.Failed) != 0 {
		t.Fatalf("at start: %+v", got)
	}
	tr.Done(SearchSync, nil)
	tr.Done(KnowledgeCounters, nil)
	if got := tr.Status(); got.Ready || !reflect.DeepEqual(got.Warming, []Task{WhiteboardRecovery}) {
		t.Fatalf("with one task left: %+v", got)
	}
	if _, ok := tr.ReadyAfter(); ok {
		t.Fatal("ReadyAfter answered before every task finished")
	}
	c.at = c.at.Add(1500 * time.Millisecond)
	tr.Done(WhiteboardRecovery, nil)
	if got := tr.Status(); !got.Ready || len(got.Warming) != 0 || len(got.Failed) != 0 {
		t.Fatalf("after every task: %+v", got)
	}
	if after, ok := tr.ReadyAfter(); !ok || after != 1500*time.Millisecond {
		t.Fatalf("ReadyAfter = %v, %v", after, ok)
	}
}

func TestAFailedTaskIsReportedAndDoesNotKeepTheInstallUnready(t *testing.T) {
	c := &clock{at: time.Unix(1000, 0)}
	tr := New(c.now, StartTasks()...)
	announced := 0
	tr.OnReady(func(time.Duration) { announced++ })
	tr.Done(KnowledgeCounters, errors.New("boom"))
	if got := tr.Status(); got.Ready || len(got.Failed) != 1 {
		t.Fatalf("with tasks still warming: %+v", got)
	}
	tr.Done(SearchSync, nil)
	c.at = c.at.Add(time.Second)
	tr.Done(WhiteboardRecovery, nil)
	got := tr.Status()
	if !got.Ready || len(got.Warming) != 0 || !reflect.DeepEqual(got.Failed, []Task{KnowledgeCounters}) {
		t.Fatalf("status = %+v, want ready with knowledge_counters failed", got)
	}
	if after, ok := tr.ReadyAfter(); !ok || after != time.Second {
		t.Fatalf("ReadyAfter = %v, %v", after, ok)
	}
	if announced != 1 {
		t.Fatalf("announced %d times, want once", announced)
	}
}

func instant(slept *[]time.Duration) func(context.Context, time.Duration) error {
	return func(_ context.Context, d time.Duration) error {
		*slept = append(*slept, d)
		return nil
	}
}

func TestRetryTriesAFailingPassAFewTimesWithGrowingWaits(t *testing.T) {
	var slept []time.Duration
	calls := 0
	boom := errors.New("boom")
	err := Retry{Attempts: 3, Backoff: time.Second, Sleep: instant(&slept)}.Do(context.Background(), func(context.Context) error {
		calls++
		return boom
	})
	if !errors.Is(err, boom) || calls != 3 {
		t.Fatalf("err = %v after %d calls, want boom after 3", err, calls)
	}
	if !reflect.DeepEqual(slept, []time.Duration{time.Second, 2 * time.Second}) {
		t.Fatalf("waits = %v", slept)
	}
}

func TestRetryStopsAtTheFirstSuccess(t *testing.T) {
	var slept []time.Duration
	calls := 0
	err := Retry{Attempts: 3, Sleep: instant(&slept)}.Do(context.Background(), func(context.Context) error {
		calls++
		if calls < 2 {
			return errors.New("once")
		}
		return nil
	})
	if err != nil || calls != 2 || len(slept) != 1 {
		t.Fatalf("err = %v, calls = %d, waits = %v", err, calls, slept)
	}
}

func TestRetryStopsWhenTheContextEnds(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	err := Retry{Attempts: 5, Backoff: time.Hour}.Do(ctx, func(context.Context) error {
		calls++
		cancel()
		return errors.New("boom")
	})
	if err == nil || calls != 1 {
		t.Fatalf("err = %v after %d calls, want one call", err, calls)
	}
}

func TestRetryStopsWhenTheWaitIsInterrupted(t *testing.T) {
	calls := 0
	err := Retry{Attempts: 5, Sleep: func(context.Context, time.Duration) error { return context.Canceled }}.Do(context.Background(), func(context.Context) error {
		calls++
		return errors.New("boom")
	})
	if err == nil || calls != 1 {
		t.Fatalf("err = %v after %d calls, want one call", err, calls)
	}
}

func TestReadyStaysReadyAndASecondResultChangesNothing(t *testing.T) {
	announced := 0
	tr := New(nil, SearchSync)
	tr.OnReady(func(time.Duration) { announced++ })
	tr.Done(SearchSync, nil)
	tr.Done(SearchSync, errors.New("late"))
	tr.Done(KnowledgeCounters, errors.New("unknown task"))
	if got := tr.Status(); !got.Ready || len(got.Failed) != 0 {
		t.Fatalf("status = %+v", got)
	}
	if announced != 1 {
		t.Fatalf("announced %d times, want once", announced)
	}
}

func TestANilTrackerIsReady(t *testing.T) {
	var tr *Tracker
	tr.Done(SearchSync, errors.New("ignored"))
	if got := tr.Status(); !got.Ready {
		t.Fatalf("status = %+v", got)
	}
	if _, ok := tr.ReadyAfter(); !ok {
		t.Fatal("a nil tracker is not ready")
	}
}
