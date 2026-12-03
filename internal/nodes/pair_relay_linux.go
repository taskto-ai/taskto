package nodes

import (
	"os"
	"sync"
	"time"
)

const (
	gatePairRequestFD = 5
	gatePairReplyFD   = 6
)

type pairPipes struct {
	gateRequest, gateReply             *os.File
	supervisorRequest, supervisorReply *os.File
}

func newPairPipes() (*pairPipes, error) {
	p := &pairPipes{}
	var err error
	if p.gateRequest, p.supervisorRequest, err = os.Pipe(); err != nil {
		return nil, err
	}
	if p.supervisorReply, p.gateReply, err = os.Pipe(); err != nil {
		p.closeAll()
		return nil, err
	}
	return p, nil
}

func (p *pairPipes) closeAll() {
	for _, f := range []*os.File{p.gateRequest, p.gateReply, p.supervisorRequest, p.supervisorReply} {
		if f != nil {
			_ = f.Close()
		}
	}
}

func (p *pairPipes) closeGateEnds() {
	_ = p.gateRequest.Close()
	_ = p.gateReply.Close()
}

type pairRelay struct {
	mu      sync.Mutex
	pipes   *pairPipes
	busy    bool
	timeout time.Duration
}

func (r *pairRelay) attach(p *pairPipes) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.pipes = p
}

func (r *pairRelay) detach(p *pairPipes) {
	r.mu.Lock()
	if r.pipes == p {
		r.pipes = nil
	}
	r.mu.Unlock()
	_ = p.supervisorRequest.Close()
	_ = p.supervisorReply.Close()
}

func (r *pairRelay) submit(body []byte) (pairStatus, string) {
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
	timeout := r.timeout
	r.mu.Unlock()
	if timeout == 0 {
		timeout = pairSubmitTimeout
	}
	defer func() {
		r.mu.Lock()
		r.busy = false
		r.mu.Unlock()
	}()
	deadline := time.Now().Add(timeout)
	if p.supervisorRequest.SetWriteDeadline(deadline) != nil || p.supervisorReply.SetReadDeadline(deadline) != nil {
		return pairFailed, ""
	}
	status, phrase, err := func() (pairStatus, string, error) {
		if err := writePairFrame(p.supervisorRequest, body); err != nil {
			return 0, "", err
		}
		return readPairReply(p.supervisorReply)
	}()
	if err != nil {
		r.detach(p)
		return pairFailed, ""
	}
	return status, phrase
}
