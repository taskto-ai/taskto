//go:build linux || darwin || windows

package nodes

import (
	"context"
	"io"
	"maps"
	"reflect"
	"slices"
	"sync"
	"time"

	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/nodeactivity"
)

const activityEvery = 2 * time.Second

type activitySource func() []nodeactivity.Item

type activityBoard struct {
	mu      sync.Mutex
	sources map[string]activitySource
}

func (b *activityBoard) set(name string, source activitySource) {
	if b == nil || source == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.sources == nil {
		b.sources = map[string]activitySource{}
	}
	b.sources[name] = source
}

func (b *activityBoard) running() []nodeactivity.Item {
	b.mu.Lock()
	sources := slices.Collect(maps.Values(b.sources))
	b.mu.Unlock()
	var running []nodeactivity.Item
	for _, source := range sources {
		running = append(running, source()...)
	}
	return running
}

func (b *activityBoard) watchBrowser(open func() []browser.Kind) {
	b.set("browser", func() []nodeactivity.Item {
		var items []nodeactivity.Item
		for _, kind := range open() {
			items = append(items, nodeactivity.Item{Kind: nodeactivity.Browser, Name: string(kind)})
		}
		return items
	})
}

func tellActivity(ctx context.Context, every time.Duration, report func() nodeactivity.Report, app io.Writer) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	var told *nodeactivity.Report
	for {
		if now := report(); told == nil || !reflect.DeepEqual(*told, now) {
			line, err := now.Line()
			if err != nil {
				return
			}
			if _, err := app.Write(line); err != nil {
				return
			}
			told = &now
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			return
		}
	}
}
