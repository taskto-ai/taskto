//go:build linux || darwin

package nodes

import (
	"io"
	"os"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

type fakeGate struct {
	requests chan []byte
	release  chan struct{}
}

func startFakeGate(t *testing.T, pipes *pairPipes, status pairStatus, phrase string) *fakeGate {
	t.Helper()
	g := &fakeGate{requests: make(chan []byte, 64), release: make(chan struct{})}
	go func() {
		for seq := uint64(1); ; seq++ {
			body, err := readPairFrame(pipes.gateRequest)
			if err != nil {
				return
			}
			g.requests <- body
			<-g.release
			reply, _ := encodeGateReply(seq, status, phrase)
			if _, err := pipes.gateReply.Write(reply); err != nil {
				return
			}
		}
	}()
	return g
}

func attachedRelay(t *testing.T) (*pairRelay, *pairPipes) {
	t.Helper()
	pipes, err := newPairPipes()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pipes.closeAll)
	relay := &pairRelay{timeout: 2 * time.Second}
	relay.attach(pipes)
	return relay, pipes
}

func TestPairRelayPassesOneRequestAndItsReply(t *testing.T) {
	relay, pipes := attachedRelay(t)
	gate := startFakeGate(t, pipes, pairPaired, "amber moon river")
	close(gate.release)
	status, phrase := relay.submit([]byte("request"))
	if status != pairPaired || phrase != "amber moon river" || string(<-gate.requests) != "request" {
		t.Fatalf("%v %q", status, phrase)
	}
}

func TestPairRelayRefusesWhenNoGateIsAttached(t *testing.T) {
	relay := &pairRelay{}
	if status, _ := relay.submit([]byte("x")); status != pairNotRunning {
		t.Fatalf("status %d", status)
	}
	relay, pipes := attachedRelay(t)
	relay.detach(pipes)
	if status, _ := relay.submit([]byte("x")); status != pairNotRunning {
		t.Fatalf("after detach: status %d", status)
	}
}

func TestPairRelayHasOneRequestInFlight(t *testing.T) {
	relay, pipes := attachedRelay(t)
	gate := startFakeGate(t, pipes, pairPaired, "amber moon river")
	first := make(chan pairStatus)
	go func() { status, _ := relay.submit([]byte("one")); first <- status }()
	<-gate.requests
	if status, _ := relay.submit([]byte("two")); status != pairBusy {
		t.Fatalf("second request: status %d", status)
	}
	select {
	case body := <-gate.requests:
		t.Fatalf("the second request reached the gate: %q", body)
	default:
	}
	close(gate.release)
	if status := <-first; status != pairPaired {
		t.Fatalf("first request: status %d", status)
	}
	if status, _ := relay.submit([]byte("three")); status != pairPaired {
		t.Fatalf("after the first finished: status %d", status)
	}
}

func TestPairRelayEndsARequestWhenTheGateGoesAway(t *testing.T) {
	relay, pipes := attachedRelay(t)
	go func() {
		_, _ = readPairFrame(pipes.gateRequest)
		pipes.closeGateEnds()
	}()
	if status, _ := relay.submit([]byte("x")); status != pairFailed {
		t.Fatalf("status %d", status)
	}
	if status, _ := relay.submit([]byte("x")); status != pairNotRunning {
		t.Fatalf("after a failure: status %d", status)
	}
}

func TestPairRelayEndsARequestAtItsDeadlineAndNeverReadsALateReplyForTheNext(t *testing.T) {
	relay, pipes := attachedRelay(t)
	relay.timeout = 100 * time.Millisecond
	gate := startFakeGate(t, pipes, pairPaired, "amber moon river")
	start := time.Now()
	if status, _ := relay.submit([]byte("slow")); status != pairFailed {
		t.Fatalf("status %d", status)
	}
	if time.Since(start) > 5*time.Second {
		t.Fatal("the request outlived its deadline")
	}
	close(gate.release)
	if status, phrase := relay.submit([]byte("next")); status != pairNotRunning || phrase != "" {
		t.Fatalf("the next request used a desynchronised pipe: %d %q", status, phrase)
	}
}

func TestPairRelayDiscardsAReplyOfTheWrongShape(t *testing.T) {
	relay, pipes := attachedRelay(t)
	go func() {
		_, _ = readPairFrame(pipes.gateRequest)
		_, _ = pipes.gateReply.Write([]byte{0, 0, 0, 0, 0, 0, 0, 1, 0, 3, 'a', 'b', 'c'})
	}()
	if status, phrase := relay.submit([]byte("x")); status != pairFailed || phrase != "" {
		t.Fatalf("%d %q", status, phrase)
	}
}

func TestPairRelayWithAClosedGateRequestPipeFails(t *testing.T) {
	relay, pipes := attachedRelay(t)
	_ = pipes.gateRequest.Close()
	if status, _ := relay.submit([]byte("x")); status != pairFailed {
		t.Fatalf("status %d", status)
	}
}

func TestPairRelayKeepsItsEndsOutOfEveryChild(t *testing.T) {
	pipes, err := newPairPipes()
	if err != nil {
		t.Fatal(err)
	}
	defer pipes.closeAll()
	for name, f := range map[string]*os.File{"supervisor request": pipes.supervisorRequest, "supervisor reply": pipes.supervisorReply, "gate request": pipes.gateRequest, "gate reply": pipes.gateReply} {
		flags, err := unix.FcntlInt(f.Fd(), unix.F_GETFD, 0)
		if err != nil || flags&unix.FD_CLOEXEC == 0 {
			t.Errorf("%s is inherited by a child that is not given it", name)
		}
	}
	flags, _ := unix.FcntlInt(pipes.gateRequest.Fd(), unix.F_GETFL, 0)
	if flags&unix.O_ACCMODE != unix.O_RDONLY {
		t.Error("the gate can write to its request pipe")
	}
	flags, _ = unix.FcntlInt(pipes.gateReply.Fd(), unix.F_GETFL, 0)
	if flags&unix.O_ACCMODE != unix.O_WRONLY {
		t.Error("the gate can read its reply pipe")
	}
}

func TestPairRelayRacingRequestsNeverDesynchronise(t *testing.T) {
	relay, pipes := attachedRelay(t)
	gate := startFakeGate(t, pipes, pairAlreadyPaired, "")
	close(gate.release)
	var wg sync.WaitGroup
	results := make(chan pairStatus, 16)
	for range 16 {
		wg.Add(1)
		go func() { defer wg.Done(); s, _ := relay.submit([]byte("x")); results <- s }()
	}
	wg.Wait()
	close(results)
	for s := range results {
		if s != pairAlreadyPaired && s != pairBusy {
			t.Fatalf("status %d", s)
		}
	}
	_, _ = io.Discard.Write(nil)
}

func TestPairRelayNeverUsesAnExtraReplyForTheNextRequest(t *testing.T) {
	relay, pipes := attachedRelay(t)
	go func() {
		_, _ = readPairFrame(pipes.gateRequest)
		reply, _ := encodeGateReply(1, pairPaired, "amber moon river")
		_, _ = pipes.gateReply.Write(append(append([]byte{}, reply...), reply...))
		_, _ = readPairFrame(pipes.gateRequest)
	}()
	if status, phrase := relay.submit([]byte("first")); status != pairFailed || phrase != "" {
		t.Fatalf("a gate that answered twice: %d %q", status, phrase)
	}
	if status, phrase := relay.submit([]byte("second")); status != pairNotRunning || phrase != "" {
		t.Fatalf("the next request used the extra reply: %d %q", status, phrase)
	}
}

func TestPairRelayRefusesAReplyThatWasWaitingBeforeTheRequest(t *testing.T) {
	relay, pipes := attachedRelay(t)
	stray, _ := encodeGateReply(1, pairPaired, "amber moon river")
	if _, err := pipes.gateReply.Write(stray); err != nil {
		t.Fatal(err)
	}
	if status, phrase := relay.submit([]byte("first")); status != pairFailed || phrase != "" {
		t.Fatalf("a reply from before the request was used: %d %q", status, phrase)
	}
	if status, _ := relay.submit([]byte("second")); status != pairNotRunning {
		t.Fatalf("the pipes were kept: status %d", status)
	}
}

func TestPairRelayNeverUsesADelayedExtraReplyForTheNextRequest(t *testing.T) {
	relay, pipes := attachedRelay(t)
	forwarded := make(chan struct{})
	go func() {
		_, _ = readPairFrame(pipes.gateRequest)
		first, _ := encodeGateReply(1, pairPaired, "amber moon river")
		_, _ = pipes.gateReply.Write(first)
		_, _ = readPairFrame(pipes.gateRequest)
		close(forwarded)
		_, _ = pipes.gateReply.Write(first)
	}()
	if status, _ := relay.submit([]byte("first")); status != pairPaired {
		t.Fatalf("first: %d", status)
	}
	if status, phrase := relay.submit([]byte("second")); status != pairFailed || phrase != "" {
		t.Fatalf("the second request was answered with the first one's reply: %d %q", status, phrase)
	}
	<-forwarded
	if status, _ := relay.submit([]byte("third")); status != pairNotRunning {
		t.Fatalf("the pipes were kept: status %d", status)
	}
}
