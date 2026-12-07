package cliworker

import (
	"os"
	"sync/atomic"
	"testing"
	"time"
)

func TestAWorkersGroupCheckIsItsOwnAndAWaitOfAnEarlierWorkerNeverReadsALaterOne(t *testing.T) {
	earlier, later := &Worker{}, &Worker{}
	var earlierAsked, laterAsked atomic.Int64
	earlier.setGroupCheck(func(int) bool { earlierAsked.Add(1); return true })
	later.setGroupCheck(func(int) bool { laterAsked.Add(1); return false })

	left := make(chan bool, 1)
	go func() { left <- earlier.waitGroupGone(os.Getpid(), 300*time.Millisecond) }()
	time.Sleep(50 * time.Millisecond)

	if later.waitGroupGone(os.Getpid(), time.Second) != true {
		t.Fatal("the later worker's own checker says its group is gone")
	}
	if gone := <-left; gone {
		t.Fatal("the earlier worker's wait read the later worker's checker")
	}
	if earlierAsked.Load() == 0 || laterAsked.Load() != 1 {
		t.Fatalf("earlier asked %d, later asked %d", earlierAsked.Load(), laterAsked.Load())
	}
	if (&Worker{}).groupAlive(1 << 30) {
		t.Fatal("a worker with no checker of its own used another's")
	}
}

func TestARestoredGroupCheckPutsBackThePreviousOneOfThatWorkerOnly(t *testing.T) {
	a, b := &Worker{}, &Worker{}
	a.setGroupCheck(func(int) bool { return true })
	b.setGroupCheck(func(int) bool { return true })
	restore := func() func() {
		old := a.setGroupCheck(func(int) bool { return false })
		return func() { a.setGroupCheck(old) }
	}()
	if a.groupAlive(1) || !b.groupAlive(1) {
		t.Fatal("a checker set on one worker reached the other")
	}
	restore()
	if !a.groupAlive(1) {
		t.Fatal("the previous checker was not put back")
	}
}
