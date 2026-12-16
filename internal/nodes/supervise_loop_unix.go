//go:build linux || darwin

package nodes

import (
	"context"
	"fmt"
	"os"
	"time"
)

const (
	superviseMinBackoff = time.Second
	superviseMaxBackoff = 30 * time.Second
	superviseStableRun  = time.Minute
)

type superviseClock struct {
	now   func() time.Time
	sleep func(context.Context, time.Duration)
}

func realSuperviseClock() superviseClock {
	return superviseClock{now: time.Now, sleep: func(ctx context.Context, d time.Duration) {
		timer := time.NewTimer(d)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-ctx.Done():
		}
	}}
}

func superviseLoop(ctx context.Context, clock superviseClock, report func(error), run func(context.Context) error) error {
	delay := superviseMinBackoff
	for {
		started := clock.now()
		err := run(ctx)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		report(err)
		if clock.now().Sub(started) >= superviseStableRun {
			delay = superviseMinBackoff
		}
		clock.sleep(ctx, delay)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		delay = min(delay*2, superviseMaxBackoff)
	}
}

func reportSupervised(err error) {
	_, _ = fmt.Fprintf(os.Stderr, "taskto node supervise: %v; starting again\n", err)
}
