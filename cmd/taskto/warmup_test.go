package main

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/drain"
	"taskto.ai/taskto/internal/knowledge"
	"taskto.ai/taskto/internal/quota"
	"taskto.ai/taskto/internal/readiness"
)

var warmAuthor = knowledge.Author{Name: "Alice", Email: "alice@example.com"}

func TestAfterARestartCapacityIsMeasuredOnceTheWarmUpHasRun(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	sqlDB, err := db.Open(ctx, filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if _, err := dbtest.Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'a@example.com', 'a', 'x')`,
		`INSERT INTO workspaces (id, name) VALUES (1, 'W1')`,
		`INSERT INTO spaces (id, workspace_id, kind, name) VALUES (1, 1, 'shared', 'S1')`,
		`INSERT INTO spaces (id, workspace_id, kind, name, archived_at) VALUES (2, 1, 'shared', 'Old', '2026-01-01T00:00:00Z')`,
		`INSERT INTO spaces (id, workspace_id, kind, name, owner_id) VALUES (3, 1, 'private', 'P1', 1)`,
	} {
		if _, err := sqlDB.ExecContext(ctx, q); err != nil {
			t.Fatal(err)
		}
	}
	opts := knowledge.Options{LargeFileSize: 150}
	before := knowledge.New(dataDir, opts)
	spaces, err := allSpaces(sqlDB)(ctx)
	if err != nil || len(spaces) != 3 {
		t.Fatalf("allSpaces = %v, %v", spaces, err)
	}
	for _, sp := range spaces {
		if sp.Generation == 0 {
			t.Fatalf("space %d has no generation", sp.ID)
		}
		sp.Access = access.Write
		if _, err := before.Put(ctx, sp, "a.md", []byte("hello"), "", warmAuthor, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := before.PutFile(ctx, sp, "big.bin", bytes.NewReader(bytes.Repeat([]byte("b"), 200)), "", warmAuthor, ""); err != nil {
			t.Fatal(err)
		}
	}
	expected := quota.New(sqlDB, quota.Limits{}, before).WorkspaceTotals(ctx, 1)
	if expected.VersionedErr != nil || expected.UnversionedErr != nil || expected.Unversioned != 600 {
		t.Fatalf("the totals before the restart: %+v", expected)
	}

	restarted := knowledge.New(dataDir, opts)
	svc := quota.New(sqlDB, quota.Limits{}, restarted)
	if got := svc.WorkspaceTotals(ctx, 1); got.VersionedErr == nil || got.UnversionedErr == nil {
		t.Fatalf("a restarted server had counters before anything counted: %+v", got)
	}

	stop := startKnowledgeWarmUp(ctx, restarted, allSpaces(sqlDB), time.Minute, nil, readiness.Retry{})
	deadline := time.Now().Add(30 * time.Second)
	var got quota.Totals
	for {
		got = svc.WorkspaceTotals(ctx, 1)
		if got.VersionedErr == nil && got.UnversionedErr == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the warm-up never made the totals measured: %+v", got)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	var measured int64
	for _, sp := range spaces {
		v, _, err := knowledge.New(dataDir, opts).Usage(sp)
		if err != nil {
			t.Fatal(err)
		}
		measured += v
	}
	if got.Unversioned != expected.Unversioned || got.Versioned != measured || measured <= 0 {
		t.Fatalf("totals after the warm-up %+v, want %d versioned and %d unversioned", got, measured, expected.Unversioned)
	}
}

func TestStoppingDuringTheWarmUpEndsIt(t *testing.T) {
	started, ended := make(chan struct{}), make(chan struct{})
	list := func(ctx context.Context) ([]access.Space, error) {
		close(started)
		<-ctx.Done()
		close(ended)
		return nil, ctx.Err()
	}
	stop := startKnowledgeWarmUp(context.Background(), knowledge.New(t.TempDir(), knowledge.Options{}), list, 10*time.Second, nil, readiness.Retry{})
	<-started
	if err := stop(); err != nil {
		t.Fatalf("stop = %v", err)
	}
	select {
	case <-ended:
	default:
		t.Fatal("stop returned while the warm-up was still running")
	}
}

func TestAWarmUpThatDoesNotEndIsReportedAsBusy(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	started := make(chan struct{})
	list := func(context.Context) ([]access.Space, error) {
		close(started)
		<-release
		return nil, nil
	}
	stop := startKnowledgeWarmUp(context.Background(), knowledge.New(t.TempDir(), knowledge.Options{}), list, 20*time.Millisecond, nil, readiness.Retry{})
	<-started
	if err := stop(); !errors.Is(err, drain.ErrBusy) {
		t.Fatalf("stop = %v, want drain.ErrBusy", err)
	}
}

func TestShutdownStopsTheWarmUpBeforeItWaitsForMaintenance(t *testing.T) {
	warmUpStopped := make(chan struct{})
	maint := newMaintenance(context.Background(), &shutdownReport{}, func() error {
		close(warmUpStopped)
		return nil
	})
	maintenanceEnded := false
	maint.run(func(ctx context.Context) {
		<-warmUpStopped
		<-ctx.Done()
		maintenanceEnded = true
	})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		maint.stop()
	}()
	select {
	case <-finished:
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown waited for maintenance before it stopped the warm-up")
	}
	if !maintenanceEnded {
		t.Fatal("shutdown never cancelled the maintenance")
	}
}

func TestMaintenanceCannotBeCancelledWithoutStoppingTheWarmUpFirst(t *testing.T) {
	stopped := false
	maint := newMaintenance(context.Background(), &shutdownReport{}, func() error {
		stopped = true
		return nil
	})
	sawWarmUpStopped := false
	maint.run(func(ctx context.Context) {
		<-ctx.Done()
		sawWarmUpStopped = stopped
	})
	maint.stop()
	if !sawWarmUpStopped {
		t.Fatal("the maintenance was cancelled before the warm-up was stopped")
	}
}

func TestStoppingTheWarmUpTwiceReportsABusyWarmUpOnce(t *testing.T) {
	release := make(chan struct{})
	defer close(release)
	started := make(chan struct{})
	list := func(context.Context) ([]access.Space, error) {
		close(started)
		<-release
		return nil, nil
	}
	stop := startKnowledgeWarmUp(context.Background(), knowledge.New(t.TempDir(), knowledge.Options{}), list, 20*time.Millisecond, nil, readiness.Retry{})
	<-started
	if err := stop(); !errors.Is(err, drain.ErrBusy) {
		t.Fatalf("first stop = %v, want drain.ErrBusy", err)
	}
	if err := stop(); err != nil {
		t.Fatalf("second stop = %v, want nil", err)
	}
}

func instantRetry(slept *[]time.Duration) readiness.Retry {
	return readiness.Retry{Attempts: 3, Backoff: time.Second, Sleep: func(_ context.Context, d time.Duration) error {
		*slept = append(*slept, d)
		return nil
	}}
}

func TestTheWarmUpReportsToTheReadinessTracker(t *testing.T) {
	ok := readiness.New(nil, readiness.KnowledgeCounters)
	stop := startKnowledgeWarmUp(context.Background(), knowledge.New(t.TempDir(), knowledge.Options{}), func(context.Context) ([]access.Space, error) { return nil, nil }, 10*time.Second, ok, readiness.Retry{})
	waitFor(t, "the warm-up to finish", func() bool { return ok.Status().Ready })
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

func TestAFailingWarmUpIsRetriedThenReportedFailedAndDoesNotKeepTheInstallUnready(t *testing.T) {
	var slept []time.Duration
	attempts := 0
	failing := readiness.New(nil, readiness.KnowledgeCounters)
	list := func(context.Context) ([]access.Space, error) {
		attempts++
		return nil, errors.New("listing failed")
	}
	stop := startKnowledgeWarmUp(context.Background(), knowledge.New(t.TempDir(), knowledge.Options{}), list, 10*time.Second, failing, instantRetry(&slept))
	waitFor(t, "the failed warm-up to be reported", func() bool { return len(failing.Status().Failed) == 1 })
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if got := failing.Status(); !got.Ready || len(got.Warming) != 0 || got.Failed[0] != readiness.KnowledgeCounters {
		t.Fatalf("status = %+v, want failed and ready", got)
	}
	if attempts != 3 || len(slept) != 2 {
		t.Fatalf("attempts = %d, waits = %v, want 3 attempts", attempts, slept)
	}
}

func TestAWarmUpThatSucceedsOnARetryIsNotFailed(t *testing.T) {
	var slept []time.Duration
	attempts := 0
	tracker := readiness.New(nil, readiness.KnowledgeCounters)
	list := func(context.Context) ([]access.Space, error) {
		attempts++
		if attempts == 1 {
			return nil, errors.New("listing failed")
		}
		return nil, nil
	}
	stop := startKnowledgeWarmUp(context.Background(), knowledge.New(t.TempDir(), knowledge.Options{}), list, 10*time.Second, tracker, instantRetry(&slept))
	waitFor(t, "the warm-up to finish", func() bool { return tracker.Status().Ready })
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if got := tracker.Status(); len(got.Failed) != 0 {
		t.Fatalf("status = %+v", got)
	}
}

func TestAWhiteboardRecoveryErrorIsRetriedThenReportedFailed(t *testing.T) {
	var slept []time.Duration
	attempts := 0
	tracker := readiness.New(nil, readiness.WhiteboardRecovery)
	recoverBoards := func(context.Context) error {
		attempts++
		return errors.New("finding the boards failed")
	}
	recoverWhiteboards(context.Background(), recoverBoards, tracker, instantRetry(&slept))
	got := tracker.Status()
	if !got.Ready || len(got.Warming) != 0 || !reflect.DeepEqual(got.Failed, []readiness.Task{readiness.WhiteboardRecovery}) {
		t.Fatalf("status = %+v, want whiteboard_recovery failed and ready", got)
	}
	if attempts != 3 || len(slept) != 2 {
		t.Fatalf("attempts = %d, waits = %v, want 3 attempts", attempts, slept)
	}
}

func TestAWhiteboardRecoveryThatSucceedsOnARetryIsNotFailed(t *testing.T) {
	var slept []time.Duration
	attempts := 0
	tracker := readiness.New(nil, readiness.WhiteboardRecovery)
	recoverWhiteboards(context.Background(), func(context.Context) error {
		attempts++
		if attempts < 2 {
			return errors.New("once")
		}
		return nil
	}, tracker, instantRetry(&slept))
	if got := tracker.Status(); !got.Ready || len(got.Failed) != 0 {
		t.Fatalf("status = %+v", got)
	}
}

func TestAStoppedWhiteboardRecoveryStaysWarming(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	tracker := readiness.New(nil, readiness.WhiteboardRecovery)
	recoverWhiteboards(ctx, func(context.Context) error {
		cancel()
		return ctx.Err()
	}, tracker, readiness.Retry{})
	if got := tracker.Status(); got.Ready || len(got.Failed) != 0 || len(got.Warming) != 1 {
		t.Fatalf("status = %+v", got)
	}
}

func TestStoppingTheWarmUpLeavesItWarmingNotFailed(t *testing.T) {
	tracker := readiness.New(nil, readiness.KnowledgeCounters)
	started := make(chan struct{})
	list := func(ctx context.Context) ([]access.Space, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	stop := startKnowledgeWarmUp(context.Background(), knowledge.New(t.TempDir(), knowledge.Options{}), list, 10*time.Second, tracker, readiness.Retry{})
	<-started
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if got := tracker.Status(); got.Ready || len(got.Failed) != 0 || len(got.Warming) != 1 {
		t.Fatalf("status = %+v", got)
	}
}
