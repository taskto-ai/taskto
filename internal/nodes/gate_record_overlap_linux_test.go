package nodes

import (
	"bytes"
	"runtime/pprof"
	"strings"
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
	go read()
	waitForAReadWaitingOnTheLock(t)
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

func waitForAReadWaitingOnTheLock(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var dump bytes.Buffer
		if err := pprof.Lookup("goroutine").WriteTo(&dump, 2); err != nil {
			t.Fatal(err)
		}
		for _, stack := range strings.Split(dump.String(), "\n\n") {
			header, _, _ := strings.Cut(stack, "\n")
			if strings.Contains(stack, "nodes.readGateRecord") && (strings.Contains(header, "Mutex.Lock") || strings.Contains(header, "semacquire")) {
				return
			}
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("the second read never waited for the first")
}
