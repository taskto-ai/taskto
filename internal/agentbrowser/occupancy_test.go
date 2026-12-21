package agentbrowser

import (
	"testing"

	"taskto.ai/taskto/internal/browser"
)

func TestOccupancyIsKnownOnlyForABrowserManagerInThisProcess(t *testing.T) {
	var none *Service
	if _, _, ok := none.Occupancy(); ok {
		t.Fatal("a missing service reported an occupancy")
	}
	if _, _, ok := New(nil, nil, nil).Occupancy(); ok {
		t.Fatal("a service with no browsers reported an occupancy")
	}
	if _, _, ok := New(browser.NewRemote(""), nil, nil).Occupancy(); ok {
		t.Fatal("browsers in another process reported an occupancy")
	}
	m := browser.NewManager(browser.Config{Host: &browser.LocalHost{}, Max: 2})
	t.Cleanup(m.Close)
	running, limit, ok := New(m, nil, nil).Occupancy()
	if !ok || running != 0 || limit != 2 {
		t.Fatalf("running %d, limit %d, ok %v", running, limit, ok)
	}
}
