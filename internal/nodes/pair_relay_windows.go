package nodes

import (
	"bytes"
	"context"
	"os"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const pairRelayTimeout = 30 * time.Second

var peekNamedPipe = windows.NewLazySystemDLL("kernel32.dll").NewProc("PeekNamedPipe")

type PairRelay struct {
	Timeout time.Duration
	mu      sync.Mutex
	pipes   *relayPipes
	busy    bool
}

type relayPipes struct {
	request, reply *os.File
	sent           uint64
}

func (r *PairRelay) Attach(request, reply *os.File) func() {
	p := &relayPipes{request: request, reply: reply}
	r.mu.Lock()
	r.pipes = p
	r.mu.Unlock()
	return func() { r.detach(p) }
}

func (r *PairRelay) detach(p *relayPipes) {
	r.mu.Lock()
	if r.pipes == p {
		r.pipes = nil
	}
	r.mu.Unlock()
	go func() {
		_ = p.request.Close()
		_ = p.reply.Close()
	}()
}

func (r *PairRelay) Handle(_ context.Context, message []byte) []byte {
	status, phrase := pairFailed, ""
	reader := bytes.NewReader(message)
	if body, err := readPairFrame(reader); err == nil && reader.Len() == 0 {
		status, phrase = r.submit(body)
	}
	reply, err := encodePairReply(status, phrase)
	if err != nil {
		reply, _ = encodePairReply(pairFailed, "")
	}
	return reply
}

type relayResult struct {
	status pairStatus
	phrase string
	err    error
}

func (r *PairRelay) submit(body []byte) (pairStatus, string) {
	r.mu.Lock()
	p := r.pipes
	if p == nil {
		r.mu.Unlock()
		return pairNotRunning, ""
	}
	if r.busy {
		r.mu.Unlock()
		return pairBusy, ""
	}
	r.busy = true
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.busy = false
		r.mu.Unlock()
	}()
	timeout := r.Timeout
	if timeout == 0 {
		timeout = pairRelayTimeout
	}
	done := make(chan relayResult, 1)
	go func() { done <- r.exchange(p, body) }()
	select {
	case result := <-done:
		if result.err != nil {
			r.detach(p)
			return pairFailed, ""
		}
		return result.status, result.phrase
	case <-time.After(timeout):
		r.detach(p)
		return pairFailed, ""
	}
}

func (r *PairRelay) exchange(p *relayPipes, body []byte) relayResult {
	if pairReplyPending(p.reply) {
		return relayResult{err: errPairRequest}
	}
	if err := writePairFrame(p.request, body); err != nil {
		return relayResult{err: err}
	}
	p.sent++
	status, phrase, err := readGateReply(p.reply, p.sent)
	if err == nil && pairReplyPending(p.reply) {
		err = errPairRequest
	}
	return relayResult{status, phrase, err}
}

func pairReplyPending(f *os.File) bool {
	var available uint32
	ok, _, _ := peekNamedPipe.Call(f.Fd(), 0, 0, 0, uintptr(unsafe.Pointer(&available)), 0)
	return ok == 0 || available != 0
}
