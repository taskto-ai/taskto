//go:build linux || darwin || windows

package nodes

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"sync"
	"time"

	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/nodeactivity"
)

const activityEvery = 2 * time.Second

type activitySource func() []nodeactivity.Item

type activityBoard struct {
	app     bool
	mu      sync.Mutex
	sources map[string]activitySource
	files   fileWork
	end     func()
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

func (b *activityBoard) endWith(end func()) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.end = end
}

func (b *activityBoard) endTurns() {
	b.mu.Lock()
	end := b.end
	b.mu.Unlock()
	if end != nil {
		end()
	}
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

func (b *activityBoard) report(hold nodeactivity.Holding) nodeactivity.Report {
	return nodeactivity.New(hold.Paused(), b.running())
}

func (b *activityBoard) mount(account cliowner.Account, hold nodeactivity.Holding) nodeMount {
	user := strconv.FormatInt(account.User, 10)
	answer := func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("user") != user || r.URL.RawQuery != "" {
			writeNodeNotFound(w, r)
			return
		}
		asked := r.Header.Values(activityHeader)
		now := b.report(hold)
		if !slices.Contains(asked, activityWithModel) {
			now.Running = slices.DeleteFunc(now.Running, func(i nodeactivity.Item) bool { return i.Kind == nodeactivity.Model })
		}
		reply := activityReply{Paused: &now.Paused, Running: &now.Running, App: &b.app, Version: NodeVersion}
		if slices.Contains(asked, activityWithRefusal) {
			refuses := hold.AccountUnsafe()
			reply.Refuses = &refuses
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(reply)
	}
	return func(mux *http.ServeMux) {
		mux.Handle("GET /activity/users/{user}", requireIdentity(account, http.HandlerFunc(answer)))
	}
}

func tellActivity(ctx context.Context, every time.Duration, report func() nodeactivity.Report, refusal func() nodeactivity.Refusal, app io.Writer) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	var told *nodeactivity.Report
	var refused nodeactivity.Refusal
	for {
		if now := refusal(); now != refused {
			if _, err := app.Write(now.Line()); err != nil {
				return
			}
			refused = now
		}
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
