package nodes

import (
	"bytes"
	"context"
	"encoding/binary"
	"os"
	"sync"
	"testing"
	"time"
)

type fakeGate struct {
	request, reply *os.File
}

func newRelayPair(t *testing.T) (*PairRelay, fakeGate, func()) {
	t.Helper()
	gateRequest, supervisorRequest, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	supervisorReply, gateReply, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	relay := &PairRelay{Timeout: 3 * time.Second}
	detach := relay.Attach(supervisorRequest, supervisorReply)
	return relay, fakeGate{gateRequest, gateReply}, detach
}

func (g fakeGate) answer(t *testing.T, seq uint64, status pairStatus, phrase string) {
	t.Helper()
	if _, err := readPairFrame(g.request); err != nil {
		t.Error(err)
		return
	}
	reply, err := encodeGateReply(seq, status, phrase)
	if err != nil {
		t.Error(err)
		return
	}
	if _, err := g.reply.Write(reply); err != nil {
		t.Error(err)
	}
}

func pairRelayMessage(t *testing.T) []byte {
	t.Helper()
	body, err := encodePairRequest(testPairRequest())
	if err != nil {
		t.Fatal(err)
	}
	var frame bytes.Buffer
	if err := writePairFrame(&frame, body); err != nil {
		t.Fatal(err)
	}
	return frame.Bytes()
}

func pairRelayStatus(t *testing.T, reply []byte) (pairStatus, string) {
	t.Helper()
	status, phrase, err := readPairReply(bytes.NewReader(reply))
	if err != nil {
		t.Fatal(err)
	}
	return status, phrase
}

func TestRelayCarriesTheRequestToTheGateAndTheReplyBack(t *testing.T) {
	relay, gate, detach := newRelayPair(t)
	defer detach()
	for seq := uint64(1); seq <= 2; seq++ {
		done := make(chan struct{})
		go func() { defer close(done); gate.answer(t, seq, pairPaired, "amber moon river") }()
		status, phrase := pairRelayStatus(t, relay.Handle(context.Background(), pairRelayMessage(t)))
		<-done
		if status != pairPaired || phrase != "amber moon river" {
			t.Fatal(status, phrase)
		}
	}
}

func TestRelayIsNotRunningWithoutAGateAndAfterItEnds(t *testing.T) {
	relay := &PairRelay{}
	if status, _ := pairRelayStatus(t, relay.Handle(context.Background(), pairRelayMessage(t))); status != pairNotRunning {
		t.Fatal(status)
	}
	relay, _, detach := newRelayPair(t)
	detach()
	if status, _ := pairRelayStatus(t, relay.Handle(context.Background(), pairRelayMessage(t))); status != pairNotRunning {
		t.Fatal(status)
	}
}

func TestRelayAnswersBusyToASecondRequestAndKeepsTheFirst(t *testing.T) {
	relay, gate, detach := newRelayPair(t)
	defer detach()
	first := make(chan pairStatus, 1)
	go func() {
		status, _ := pairRelayStatus(t, relay.Handle(context.Background(), pairRelayMessage(t)))
		first <- status
	}()
	for range 100 {
		relay.mu.Lock()
		busy := relay.busy
		relay.mu.Unlock()
		if busy {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if status, _ := pairRelayStatus(t, relay.Handle(context.Background(), pairRelayMessage(t))); status != pairBusy {
		t.Fatal(status)
	}
	gate.answer(t, 1, pairRefused, "")
	if status := <-first; status != pairRefused {
		t.Fatal(status)
	}
}

func TestRelayFailsAndDetachesOnASilentGate(t *testing.T) {
	relay, _, detach := newRelayPair(t)
	defer detach()
	relay.Timeout = 200 * time.Millisecond
	if status, _ := pairRelayStatus(t, relay.Handle(context.Background(), pairRelayMessage(t))); status != pairFailed {
		t.Fatal(status)
	}
	if status, _ := pairRelayStatus(t, relay.Handle(context.Background(), pairRelayMessage(t))); status != pairNotRunning {
		t.Fatal(status)
	}
}

func TestRelayFailsOnAWrongSequenceOrAnExtraReply(t *testing.T) {
	for name, send := range map[string]func(fakeGate){
		"sequence": func(g fakeGate) { g.answer(t, 9, pairRefused, "") },
		"extra": func(g fakeGate) {
			g.answer(t, 1, pairRefused, "")
			extra, _ := encodeGateReply(2, pairRefused, "")
			_, _ = g.reply.Write(extra)
		},
	} {
		relay, gate, detach := newRelayPair(t)
		var wg sync.WaitGroup
		wg.Go(func() { send(gate) })
		status, _ := pairRelayStatus(t, relay.Handle(context.Background(), pairRelayMessage(t)))
		wg.Wait()
		detach()
		if status != pairFailed {
			t.Errorf("%s: %d", name, status)
		}
	}
}

func TestRelayRefusesAMessageThatIsNotOneFrame(t *testing.T) {
	relay, _, detach := newRelayPair(t)
	defer detach()
	message := pairRelayMessage(t)
	for name, bad := range map[string][]byte{
		"trailing": append(append([]byte{}, message...), 0),
		"short":    message[:len(message)-1],
		"length":   binary.BigEndian.AppendUint32(nil, 1<<20),
	} {
		if status, _ := pairRelayStatus(t, relay.Handle(context.Background(), bad)); status != pairFailed {
			t.Errorf("%s: %d", name, status)
		}
	}
}
