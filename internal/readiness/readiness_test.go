package readiness

import (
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

func TestAFailedTaskIsReportedAndNeverReady(t *testing.T) {
	tr := New(nil, StartTasks()...)
	tr.Done(KnowledgeCounters, errors.New("boom"))
	tr.Done(SearchSync, nil)
	tr.Done(WhiteboardRecovery, nil)
	got := tr.Status()
	if got.Ready || len(got.Warming) != 0 || !reflect.DeepEqual(got.Failed, []Task{KnowledgeCounters}) {
		t.Fatalf("status = %+v, want failed knowledge_counters and not ready", got)
	}
	if _, ok := tr.ReadyAfter(); ok {
		t.Fatal("ReadyAfter answered with a failed task")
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
