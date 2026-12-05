package nodes

import "context"

type gateOperation func(ctx context.Context, body []byte) ([]byte, error)

type gateOperations map[byte]gateOperation

func (g *gateLink) request(ctx context.Context, f linkFrame) error {
	if g.isRunning(f.id) || !g.writer.admitsRequests() || ctx.Err() != nil {
		return errLinkFrame
	}
	run, status, err := g.admit(f.id, f.payload[0])
	if err != nil {
		return err
	}
	if run == nil {
		return g.reply(f.id, status, nil)
	}
	g.workers.Add(1)
	go func() {
		defer g.workers.Done()
		g.perform(ctx, f.id, run, f.payload[1:])
	}()
	return nil
}

func (g *gateLink) isRunning(id uint32) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	_, running := g.inflight[id]
	return running
}

func (g *gateLink) admit(id uint32, op byte) (gateOperation, byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, running := g.inflight[id]; running {
		return nil, 0, errLinkFrame
	}
	run, known := g.ops[op]
	switch {
	case !known:
		return nil, statusUnsupported, nil
	case len(g.inflight) >= requestSlots:
		return nil, statusBusy, nil
	}
	if g.inflight == nil {
		g.inflight = map[uint32]struct{}{}
	}
	g.inflight[id] = struct{}{}
	return run, 0, nil
}

func (g *gateLink) perform(ctx context.Context, id uint32, run gateOperation, body []byte) {
	status := statusOK
	result, err := run(ctx, body)
	if err != nil || len(result) > requestBodyLimit {
		status, result = statusFailed, nil
	}
	if ctx.Err() == nil {
		_ = g.reply(id, status, result)
	}
	g.mu.Lock()
	delete(g.inflight, id)
	g.mu.Unlock()
}

func (g *gateLink) reply(id uint32, status byte, body []byte) error {
	return g.writer.write(frameReply, id, append([]byte{status}, body...))
}
