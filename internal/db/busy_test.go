package db

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

func TestIsBusyRecognisesBothCodesThroughWrapping(t *testing.T) {
	sqlDB := openShortBusy(t, nil)
	holder, err := sqlDB.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback() }()
	_, busyErr := sqlDB.Exec(`INSERT INTO t (v) VALUES ('x')`)
	if !IsBusy(busyErr) {
		t.Fatalf("IsBusy(%v) = false", busyErr)
	}
	if !IsBusy(fmt.Errorf("saving: %w", busyErr)) || !IsBusy(errors.Join(errors.New("other"), busyErr)) {
		t.Fatal("a wrapped busy error was not recognised")
	}
}

func TestIsBusyNeverMatchesWhatIsNotBusy(t *testing.T) {
	sqlDB := openShortBusy(t, nil)
	_, constraint := sqlDB.Exec(`INSERT INTO t (v) VALUES (NULL)`)
	for name, err := range map[string]error{
		"nil":              nil,
		"plain":            errors.New("database is locked"),
		"constraint":       constraint,
		"canceled":         context.Canceled,
		"deadline":         context.DeadlineExceeded,
		"wrapped canceled": fmt.Errorf("saving: %w", context.Canceled),
		"wrapped deadline": fmt.Errorf("saving: %w", context.DeadlineExceeded),
	} {
		if IsBusy(err) {
			t.Fatalf("IsBusy(%s: %v) = true", name, err)
		}
	}
}

func TestAWaitEndedByTheContextIsNotBusy(t *testing.T) {
	sqlDB := openShortBusy(t, nil, "_busy_timeout=1", "_busy_timeout=5000")
	holder, err := sqlDB.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback() }()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	ctx, mark := WithBusyMark(ctx)
	_, err = sqlDB.ExecContext(ctx, `INSERT INTO t (v) VALUES ('x')`)
	if err == nil {
		t.Fatal("a write beside the open writer succeeded")
	}
	if IsBusy(err) || mark.Hit() {
		t.Fatalf("a wait the context ended is busy: %v, marked %v", err, mark.Hit())
	}
}

func TestABusyReturnMarksTheContextItWasAskedUnder(t *testing.T) {
	sqlDB := openShortBusy(t, nil)
	holder, err := sqlDB.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback() }()
	marked, mark := WithBusyMark(context.Background())
	_, other := WithBusyMark(context.Background())
	if _, err := sqlDB.ExecContext(marked, `INSERT INTO t (v) VALUES ('x')`); !IsBusy(err) {
		t.Fatalf("write = %v, want busy", err)
	}
	if !mark.Hit() || other.Hit() {
		t.Fatalf("marked = %v, another request's mark = %v", mark.Hit(), other.Hit())
	}
	if _, err := sqlDB.ExecContext(context.Background(), `INSERT INTO t (v) VALUES ('x')`); !IsBusy(err) {
		t.Fatalf("write with no mark = %v, want busy", err)
	}
}

func TestAnErrorThatIsNotBusyLeavesTheMarkClear(t *testing.T) {
	sqlDB := openShortBusy(t, nil)
	ctx, mark := WithBusyMark(context.Background())
	if _, err := sqlDB.ExecContext(ctx, `INSERT INTO t (v) VALUES (NULL)`); err == nil {
		t.Fatal("a constraint was not enforced")
	}
	if mark.Hit() {
		t.Fatal("a constraint error marked the request busy")
	}
}

func TestOpenWithBusyWaitGivesUpAfterItsWait(t *testing.T) {
	path := t.TempDir() + "/" + FileName
	sqlDB, err := OpenWithBusyWait(context.Background(), path, 20*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sqlDB.Close() }()
	if _, err := sqlDB.Exec(`CREATE TABLE t (id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	holder, err := sqlDB.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback() }()
	start := time.Now()
	_, err = sqlDB.Exec(`INSERT INTO t DEFAULT VALUES`)
	if !IsBusy(err) || time.Since(start) > 2*time.Second {
		t.Fatalf("write = %v after %v, want busy within the wait", err, time.Since(start))
	}
}
