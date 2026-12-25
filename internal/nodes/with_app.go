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
	board := &activityBoard{}
	opts.activity = board
	ctx := UntilAppEnds(context.Background(), app.In, AppEndLimit, late)
	go tellActivity(ctx, activityEvery, func() nodeactivity.Report {
		return nodeactivity.New(opts.Hold.Now() == nodeactivity.Paused, board.running())
	}, app.Out)
	return serve(ctx, opts, host)
}

func UntilAppEnds(parent context.Context, app io.Reader, limit time.Duration, late func()) context.Context {
	ctx, cancel := context.WithCancel(parent)
	go func() {
		_, _ = io.Copy(io.Discard, app)
		cancel()
		time.AfterFunc(limit, late)
	}()
	return ctx
}
