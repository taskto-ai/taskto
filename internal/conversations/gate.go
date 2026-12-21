package conversations

import (
	"context"
	"sync"

	"golang.org/x/sync/semaphore"
)

const gateHolds = 1 << 20

type Gate struct {
	mu      sync.Mutex
	slots   map[int64]*gateSlot
	holding int64
	waiting int64
}

type GateCounts struct {
	Holding int64
	Waiting int64
}

func (g *Gate) Counts() (GateCounts, bool) {
	if g == nil {
		return GateCounts{}, false
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return GateCounts{Holding: g.holding, Waiting: g.waiting}, true
}

type gateSlot struct {
	sem   *semaphore.Weighted
	users int
}

func NewGate() *Gate { return &Gate{slots: map[int64]*gateSlot{}} }

func (g *Gate) Use(ctx context.Context, conversation int64) (func(), error) {
	return g.hold(ctx, conversation, 1)
}

func (g *Gate) Change(ctx context.Context, conversation int64) (func(), error) {
	return g.hold(ctx, conversation, gateHolds)
}

func (g *Gate) hold(ctx context.Context, conversation int64, weight int64) (func(), error) {
	if g == nil {
		return func() {}, nil
	}
	g.mu.Lock()
	slot := g.slots[conversation]
	if slot == nil {
		slot = &gateSlot{sem: semaphore.NewWeighted(gateHolds)}
		g.slots[conversation] = slot
	}
	slot.users++
	granted := slot.sem.TryAcquire(weight)
	if granted {
		g.holding++
	} else {
		g.waiting++
	}
	g.mu.Unlock()
	leave := func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		if slot.users--; slot.users == 0 {
			delete(g.slots, conversation)
		}
	}
	if !granted {
		err := slot.sem.Acquire(ctx, weight)
		g.mu.Lock()
		g.waiting--
		if err == nil {
			g.holding++
		}
		g.mu.Unlock()
		if err != nil {
			leave()
			return nil, err
		}
	}
	return func() {
		slot.sem.Release(weight)
		g.mu.Lock()
		g.holding--
		g.mu.Unlock()
		leave()
	}, nil
}
