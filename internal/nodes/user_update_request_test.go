package nodes

import (
	"context"
	"errors"
	"testing"

	"taskto.ai/taskto/internal/nodes/update"
)

var (
	errProgramBusy   = errors.New("busy")
	errProgramBroken = errors.New("broken")
)

type requestFixture struct {
	kit     *releaseKit
	updater *nodeUpdater
	open    error
	pending bool
	cleared int
	reports []string
	sourced int
}

func newRequestFixture(t *testing.T) *requestFixture {
	t.Helper()
	f := &requestFixture{kit: newReleaseKit(t, "v1.2.4", "new", true), open: errProgramBusy, pending: true}
	f.updater = &nodeUpdater{
		running: "v1.2.3",
		request: func() (updateRequest, bool, error) { return updateRequest{Version: "v1.2.4"}, f.pending, nil },
		clear:   func() { f.cleared++; f.pending = false },
		lock:    func() (func(), error) { return func() {}, nil },
		source: func() (update.Source, error) {
			f.sourced++
			return f.kit.source, nil
		},
		inCopy:  func() bool { return true },
		program: func() (updateTarget, error) { return nil, f.open },
		busy:    func(err error) bool { return errors.Is(err, errProgramBusy) },
		report:  func(line string) { f.reports = append(f.reports, line) },
	}
	return f
}

func TestABusyProgramKeepsTheUpdateRequestAndAFailureAfterItClearsAndReportsIt(t *testing.T) {
	f := newRequestFixture(t)
	if f.updater.serveRequest(context.Background()) || f.cleared != 0 || len(f.reports) != 0 {
		t.Fatalf("a busy poll: cleared %d, reports %v", f.cleared, f.reports)
	}
	f.open = errProgramBroken
	if f.updater.serveRequest(context.Background()) {
		t.Fatal("installed without a program")
	}
	if f.cleared != 1 || len(f.reports) != 1 {
		t.Errorf("a failure after a busy poll: cleared %d, reports %v", f.cleared, f.reports)
	}
}

func TestAProgramThatStaysBusyEndsTheUpdateRequestWithAReportAfterABound(t *testing.T) {
	f := newRequestFixture(t)
	for range updateBusyPolls - 1 {
		f.updater.serveRequest(context.Background())
	}
	if f.cleared != 0 || len(f.reports) != 0 {
		t.Fatalf("given up early: cleared %d, reports %v", f.cleared, f.reports)
	}
	hits := f.kit.hits.Load()
	f.updater.serveRequest(context.Background())
	if f.cleared != 1 || len(f.reports) != 1 {
		t.Errorf("at the bound: cleared %d, reports %v", f.cleared, f.reports)
	}
	if f.sourced != 1 || f.kit.hits.Load() != hits {
		t.Errorf("the release was fetched again while waiting: %d sources, %d hits", f.sourced, f.kit.hits.Load()-hits)
	}
}
