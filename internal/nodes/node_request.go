package nodes

import (
	"context"
	"errors"
	"math"
)

var (
	ErrRequestTooLarge    = errors.New("the request is too large")
	ErrTooManyRequests    = errors.New("too many requests are waiting for the gate")
	ErrRequestIDs         = errors.New("the link has no request numbers left")
	ErrRequestUnsupported = errors.New("the gate does not support this request")
	ErrRequestFailed      = errors.New("the gate could not do this request")
	ErrRequestBusy        = errors.New("the gate is busy")
)

type requestResult struct {
	status byte
	body   []byte
	err    error
}

func (n *NodeLink) Request(ctx context.Context, op byte, body []byte) ([]byte, error) {
	if len(body) > requestBodyLimit {
		return nil, ErrRequestTooLarge
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case n.sending <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-n.done:
		return nil, ErrLinkClosed
	}
	id, waiting, err := n.issue()
	if err != nil {
		<-n.sending
		return nil, err
	}
	err = n.writer.write(frameRequest, id, append([]byte{op}, body...))
	<-n.sending
	if err != nil {
		return nil, ErrLinkClosed
	}
	select {
	case res := <-waiting:
		return res.outcome()
	case <-ctx.Done():
		n.forget(id)
		return nil, ctx.Err()
	}
}

func (r requestResult) outcome() ([]byte, error) {
	switch {
	case r.err != nil:
		return nil, r.err
	case r.status == statusOK:
		return r.body, nil
	case r.status == statusUnsupported:
		return nil, ErrRequestUnsupported
	case r.status == statusBusy:
		return nil, ErrRequestBusy
	}
	return nil, ErrRequestFailed
}

func (n *NodeLink) issue() (uint32, chan requestResult, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	switch {
	case n.closed:
		return 0, nil, ErrLinkClosed
	case len(n.pending) >= requestSlots:
		return 0, nil, ErrTooManyRequests
	case n.issued == math.MaxUint32:
		return 0, nil, ErrRequestIDs
	}
	n.issued++
	waiting := make(chan requestResult, 1)
	if n.pending == nil {
		n.pending = map[uint32]chan requestResult{}
	}
	n.pending[n.issued] = waiting
	return n.issued, waiting, nil
}

func (n *NodeLink) forget(id uint32) {
	n.mu.Lock()
	delete(n.pending, id)
	n.mu.Unlock()
}

func (n *NodeLink) answer(f linkFrame) error {
	status := f.payload[0]
	if status < statusOK || status > statusBusy || (status != statusOK && len(f.payload) != 1) {
		return errLinkFrame
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	waiting, known := n.pending[f.id]
	if !known {
		if f.id > n.issued {
			return errLinkFrame
		}
		return nil
	}
	delete(n.pending, f.id)
	waiting <- requestResult{status: status, body: f.payload[1:]}
	return nil
}

func (n *NodeLink) settleRequestsLocked() {
	for id, waiting := range n.pending {
		waiting <- requestResult{err: ErrLinkClosed}
		delete(n.pending, id)
	}
}
