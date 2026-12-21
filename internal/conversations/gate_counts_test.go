package conversations

import (
	"context"
	"testing"
	"time"
)

func TestGateCountsHoldingAndWaitingTurns(t *testing.T) {
	var none *Gate
	if _, ok := none.Counts(); ok {
		t.Fatal("a missing gate reported counts")
	}
	g := NewGate()
	if c, ok := g.Counts(); !ok || c != (GateCounts{}) {
		t.Fatalf("idle: %+v %v", c, ok)
	}
	release, err := g.Use(context.Background(), 1)
	if err != nil {
		t.Fatal(err)
	}
	other, err := g.Use(context.Background(), 2)
	if err != nil {
		t.Fatal(err)
	}
	if c, _ := g.Counts(); c != (GateCounts{Holding: 2}) {
		t.Fatalf("two holds granted at once were counted as queued: %+v", c)
	}
	changed := make(chan func())
	go func() {
		done, err := g.Change(context.Background(), 1)
		if err != nil {
			t.Error(err)
		}
		changed <- done
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if c, _ := g.Counts(); c.Waiting == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the change never waited")
		}
		time.Sleep(time.Millisecond)
	}
	if c, _ := g.Counts(); c.Holding != 2 || c.Waiting != 1 {
		t.Fatalf("one conversation waiting behind a turn: %+v", c)
	}
	release()
	done := <-changed
	if c, _ := g.Counts(); c.Holding != 2 || c.Waiting != 0 {
		t.Fatalf("after the turn: %+v", c)
	}
	done()
	other()
	if c, _ := g.Counts(); c != (GateCounts{}) {
		t.Fatalf("all released: %+v", c)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	hold, _ := g.Change(context.Background(), 3)
	if _, err := g.Use(ctx, 3); err == nil {
		t.Fatal("a cancelled wait was granted")
	}
	hold()
	if c, _ := g.Counts(); c != (GateCounts{}) {
		t.Fatalf("a cancelled wait stayed counted: %+v", c)
	}
}
