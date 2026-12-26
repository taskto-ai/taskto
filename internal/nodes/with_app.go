//go:build linux || darwin || windows

package nodes

import (
	"context"
	"io"
	"time"

	"taskto.ai/taskto/internal/nodeactivity"
)

const AppEndLimit = 30 * time.Second

type AppPipes struct {
	In  io.Reader
	Out io.Writer
}

func serveForApp(host userHost, opts NodeOptions, app AppPipes, late func(), serve func(context.Context, NodeOptions, userHost) error) error {
	host.updater = nil
	board := &activityBoard{app: true}
	opts.activity = board
	opts.Idle = &IdleProbe{}
	out := &sharedWriter{out: app.Out}
	quiet := &appHold{probe: opts.Idle, busy: board.busy, settle: holdSettle, held: func(bool) {}}
	if host.state != nil {
		quiet.held = host.state.work.held.Store
	}
	orders := make(chan string, 8)
	said := &orderLines{orders: orders}
	ctx := untilAppEnds(context.Background(), io.TeeReader(app.In, said), AppEndLimit, func() {
		if said.ended {
			board.endTurns()
		}
	}, late)
	go quiet.follow(ctx, orders, out)
	go tellActivity(ctx, activityEvery, func() nodeactivity.Report {
		return board.report(opts.Hold)
	}, opts.Hold.Refusal, out)
	return serve(ctx, opts, host)
}

func UntilAppEnds(parent context.Context, app io.Reader, limit time.Duration, late func()) context.Context {
	return untilAppEnds(parent, app, limit, func() {}, late)
}

func untilAppEnds(parent context.Context, app io.Reader, limit time.Duration, first, late func()) context.Context {
	ctx, cancel := context.WithCancel(parent)
	go func() {
		_, _ = io.Copy(io.Discard, app)
		first()
		cancel()
		time.AfterFunc(limit, late)
	}()
	return ctx
}
