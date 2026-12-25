//go:build linux || darwin || windows

package nodes

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"taskto.ai/taskto/internal/nodeactivity"
)

const (
	probePrivilegesEvery = 30 * time.Minute
	probeUnfinishedAgain = 5 * time.Minute
)

var errPrivilegesUnfinished = errors.New("the check did not finish in time")

type workGuard struct{ check atomic.Pointer[workCheck] }

type workCheck struct {
	identity func() error
	report   func(string)

	mu     sync.Mutex
	probed error
	told   string
}

func WorkSwitch(state *NodeState) nodeactivity.Holding {
	paused := nodeactivity.Paused.While(PauseSwitch(state))
	unsafe := nodeactivity.UnsafeAccount.While(state.work.refuses)
	return func() nodeactivity.Hold {
		if hold := paused(); hold != nodeactivity.Free {
			return hold
		}
		return unsafe()
	}
}

func (g *workGuard) refuses() bool {
	check := g.check.Load()
	return check != nil && check.refusal() != nil
}

func (g *workGuard) use(identity func() error, report func(string)) *workCheck {
	check := &workCheck{identity: identity, report: report}
	g.check.Store(check)
	return check
}

func (c *workCheck) refusal() error {
	err := c.identity()
	c.mu.Lock()
	defer c.mu.Unlock()
	if err == nil {
		err = c.probed
	}
	reason := ""
	if err != nil {
		reason = err.Error()
	}
	if reason == c.told {
		return err
	}
	c.told = reason
	if err != nil {
		c.report("nothing new starts on this computer: " + reason)
	} else {
		c.report("the account is an ordinary one again: new work starts")
	}
	return err
}

func (c *workCheck) keepProbing(ctx context.Context, probe func() error, after func(time.Duration) <-chan time.Time) {
	wait := probePrivilegesEvery
	for {
		select {
		case <-ctx.Done():
			return
		case <-after(wait):
		}
		err := probe()
		c.mu.Lock()
		c.probed = err
		c.mu.Unlock()
		_ = c.refusal()
		wait = probePrivilegesEvery
		if errors.Is(err, errPrivilegesUnfinished) {
			wait = probeUnfinishedAgain
		}
	}
}
