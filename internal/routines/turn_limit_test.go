package routines

import (
	"testing"
	"time"

	"taskto.ai/taskto/internal/instancelimits"
)

func (w *runWorld) fullInstance() (free func()) {
	w.t.Helper()
	w.st.slots = instancelimits.NewCounter(instancelimits.Turns)
	w.st.slots.SetLimit(1)
	held, err := w.st.slots.Acquire()
	if err != nil {
		w.t.Fatal(err)
	}
	return held
}

func TestARunOnAFullInstanceWaitsAndStartsOnceASlotFrees(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Busy server")
	free := w.fullInstance()
	w.at(firstDue)
	w.runDue()
	run := w.onlyRun(r.ID)
	if run.state != RunStarting || run.code != "" || run.finished != nil || w.st.submitted != 0 {
		t.Fatalf("run = %+v, submitted %d", run, w.st.submitted)
	}
	if j := w.runJob(r, w.ann); runAt(j) != "2026-12-02T11:00:00Z" {
		t.Fatalf("next = %+v", j)
	}
	free()
	w.at("2026-12-01T11:01:30Z")
	w.runDue()
	if got := w.onlyRun(r.ID); got.state != RunRunning || got.code != "" || w.st.submitted != 1 {
		t.Fatalf("run = %+v, submitted %d", got, w.st.submitted)
	}
	if n := w.scalar(`SELECT failures_in_row FROM routines WHERE id = ?`, r.ID); n != 0 {
		t.Fatalf("failures_in_row = %d", n)
	}
}

func TestAFullInstanceNeverCountsTowardTheBreaker(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Long wait")
	w.fullInstance()
	w.at(firstDue)
	w.runDue()
	for i := 0; i < MaxFailuresInRow+2; i++ {
		w.now = w.now.Add(time.Minute)
		w.runDue()
	}
	if got := w.onlyRun(r.ID); got.state != RunStarting || got.code != "" || got.finished != nil {
		t.Fatalf("run = %+v", got)
	}
	if n := w.scalar(`SELECT failures_in_row FROM routines WHERE id = ?`, r.ID); n != 0 {
		t.Fatalf("failures_in_row = %d", n)
	}
	got, err := w.svc.Get(t.Context(), w.ws, w.ann, r.ID)
	if err != nil || got.PausedAt != nil {
		t.Fatalf("routine = %+v, %v", got, err)
	}
	if n := w.scalar(`SELECT count(*) FROM routine_agent_calls WHERE routine_id = ?`, r.ID); n != 1 {
		t.Fatalf("%d agent calls held for one run", n)
	}
}
