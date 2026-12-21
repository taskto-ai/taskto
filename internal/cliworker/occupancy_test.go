//go:build unix

package cliworker_test

import (
	"context"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

func TestOccupancyCountsRunningAndWaitingTurnsAndTheBusiestPersonWithNoIdentity(t *testing.T) {
	h := newHarness(t, func(c *cliworker.Config) { c.MaxTurns, c.MaxTurnsPerUser = 5, 1 })
	h.w.SetGroupWaitForTest(-1)
	h.user(t, 1, cliworker.Claude, clitest.Scenario{SleepMS: 60_000, TermWriteMS: 200}, true)
	if o := h.w.Occupancy(); o.Running != 0 || o.Waiting != 0 || o.MaxTurns != 5 || o.MaxPerUser != 1 {
		t.Fatalf("idle: %+v", o)
	}
	first, _, err := h.w.Start(spec("first", 1, cliworker.Claude, "work"))
	if err != nil {
		t.Fatal(err)
	}
	waitEvent(t, first, cliworker.EventTool, "")
	queued, _, err := h.w.Start(spec("queued", 1, cliworker.Claude, "more"))
	if err != nil {
		t.Fatal(err)
	}
	waitEvent(t, queued, cliworker.EventNotice, "waiting for another turn")
	if o := h.w.Occupancy(); o.Running != 1 || o.Waiting != 1 || o.BusiestPerson != 1 {
		t.Fatalf("busy: %+v", o)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := h.w.Forget(ctx, acct(1)); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the queue did not empty", func() bool {
		o := h.w.Occupancy()
		return o.Running == 0 && o.Waiting == 0 && o.BusiestPerson == 0
	})
}
