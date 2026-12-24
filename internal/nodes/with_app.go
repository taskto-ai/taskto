//go:build linux || darwin || windows

package nodes

import (
	"context"
	"io"
	"time"
)

const AppEndLimit = 30 * time.Second

func UntilAppEnds(parent context.Context, app io.Reader, limit time.Duration, late func()) context.Context {
	ctx, cancel := context.WithCancel(parent)
	go func() {
		_, _ = io.Copy(io.Discard, app)
		cancel()
		time.AfterFunc(limit, late)
	}()
	return ctx
}
