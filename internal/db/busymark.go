package db

import (
	"context"
	"sync/atomic"
)

type busyMarkKey struct{}

type BusyMark struct {
	hit atomic.Bool
}

func (m *BusyMark) Hit() bool { return m.hit.Load() }

func WithBusyMark(ctx context.Context) (context.Context, *BusyMark) {
	m := &BusyMark{}
	return context.WithValue(ctx, busyMarkKey{}, m), m
}

func markBusy(ctx context.Context) {
	if m, ok := ctx.Value(busyMarkKey{}).(*BusyMark); ok {
		m.hit.Store(true)
	}
}
