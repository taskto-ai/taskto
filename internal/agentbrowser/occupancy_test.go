package agentbrowser

import (
	"context"
	"errors"
	"testing"

	"taskto.ai/taskto/internal/browser"
)

type remoteOccupant struct {
	browser.Browsers
	running, limit int
	err            error
}

func (r remoteOccupant) Occupancy(context.Context) (int, int, error) {
	return r.running, r.limit, r.err
}

func TestOccupancyIsKnownForABrowserManagerAndForBrowsersInAnotherProcess(t *testing.T) {
	ctx := context.Background()
	var none *Service
	if _, _, ok, _ := none.Occupancy(ctx); ok {
		t.Fatal("a missing service reported an occupancy")
	}
	if _, _, ok, _ := New(nil, nil, nil).Occupancy(ctx); ok {
		t.Fatal("a service with no browsers reported an occupancy")
	}
	m := browser.NewManager(browser.Config{Host: &browser.LocalHost{}, Max: 2})
	t.Cleanup(m.Close)
	running, limit, ok, err := New(m, nil, nil).Occupancy(ctx)
	if err != nil || !ok || running != 0 || limit != 2 {
		t.Fatalf("local: running %d, limit %d, ok %v, %v", running, limit, ok, err)
	}
	running, limit, ok, err = New(remoteOccupant{running: 1, limit: 4}, nil, nil).Occupancy(ctx)
	if err != nil || !ok || running != 1 || limit != 4 {
		t.Fatalf("remote: running %d, limit %d, ok %v, %v", running, limit, ok, err)
	}
	gone := errors.New("the worker is gone")
	if _, _, ok, err := New(remoteOccupant{err: gone}, nil, nil).Occupancy(ctx); !ok || !errors.Is(err, gone) {
		t.Fatalf("a worker that fails: ok %v, %v", ok, err)
	}
	if _, _, ok, err := New(browser.NewRemote(""), nil, nil).Occupancy(ctx); !ok || err == nil {
		t.Fatalf("an unreachable worker: ok %v, %v", ok, err)
	}
}
