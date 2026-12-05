package nodes

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestTwoOverlappingReadsOfThePairedRecordAreBothPaired(t *testing.T) {
	state, dir, uid, gid := unprivilegedState(t)
	good := gateRecord{credential: testCredential(), server: "https://taskto.example", account: testAccount}
	writeRecordFile(t, dir, good.encode(), 0600)
	defer restoreCredentialSeams()
	entered, release := make(chan struct{}), make(chan struct{})
	var syncs atomic.Int32
	syncDirectory = func(int) error {
		if syncs.Add(1) == 1 {
			close(entered)
			<-release
		}
		return nil
	}
	type result struct {
		record gateRecord
		state  recordState
	}
	results := make(chan result, 2)
	var both sync.WaitGroup
	both.Add(2)
	read := func() {
		defer both.Done()
		record, got := readGateRecord(state, uid, gid)
		results <- result{record, got}
	}
	go read()
	<-entered
	second := make(chan struct{})
	go func() {
		close(second)
		read()
	}()
	<-second
	close(release)
	done := make(chan struct{})
	go func() { both.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("a read did not end")
	}
	close(results)
	for got := range results {
		if got.state != recordPaired || got.record != good {
			t.Fatalf("an overlapping read was state %d with %+v", got.state, got.record)
		}
	}
}
