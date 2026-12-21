package db

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"log/slog"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

type slowReports struct {
	mu    sync.Mutex
	lines []string
}

func (r *slowReports) watch(threshold time.Duration) txWatch {
	return txWatch{
		threshold: threshold,
		report: func(held time.Duration, pcs []uintptr) {
			r.mu.Lock()
			defer r.mu.Unlock()
			r.lines = append(r.lines, held.String()+" "+callerOf(pcs))
		},
	}
}

func (r *slowReports) all() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.lines...)
}

func openWatchedTest(t *testing.T, threshold time.Duration) (*sql.DB, *slowReports) {
	t.Helper()
	reports := &slowReports{}
	sqlDB, err := openWatched(context.Background(), filepath.Join(t.TempDir(), FileName), reports.watch(threshold), func(c driver.Connector) driver.Connector { return c })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if _, err := sqlDB.Exec("CREATE TABLE t (v TEXT)"); err != nil {
		t.Fatal(err)
	}
	return sqlDB, reports
}

func holdWriteTransaction(t *testing.T, sqlDB *sql.DB, hold time.Duration) {
	t.Helper()
	tx, err := sqlDB.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec("INSERT INTO t (v) VALUES ('secret-value')"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(hold)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func TestSlowWriteTransactionIsReportedWithItsCaller(t *testing.T) {
	sqlDB, reports := openWatchedTest(t, 20*time.Millisecond)
	holdWriteTransaction(t, sqlDB, 60*time.Millisecond)
	lines := reports.all()
	if len(lines) != 1 {
		t.Fatalf("reports = %v, want one", lines)
	}
	if !strings.Contains(lines[0], "holdWriteTransaction") || !strings.Contains(lines[0], "slowtx_test.go:") {
		t.Fatalf("report %q does not name the caller", lines[0])
	}
	if strings.Contains(lines[0], "secret-value") || strings.Contains(lines[0], "INSERT") {
		t.Fatalf("report %q holds SQL or a value", lines[0])
	}
}

func TestSlowWriteTransactionIsReportedOnRollback(t *testing.T) {
	sqlDB, reports := openWatchedTest(t, 20*time.Millisecond)
	tx, err := sqlDB.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(60 * time.Millisecond)
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if got := reports.all(); len(got) != 1 {
		t.Fatalf("reports = %v, want one", got)
	}
}

func TestFastAndReadOnlyTransactionsAreNotReported(t *testing.T) {
	sqlDB, reports := openWatchedTest(t, 40*time.Millisecond)
	holdWriteTransaction(t, sqlDB, 0)
	tx, err := sqlDB.BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(80 * time.Millisecond)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if got := reports.all(); len(got) != 0 {
		t.Fatalf("reports = %v, want none", got)
	}
}

func TestSlowWriteTransactionLogLine(t *testing.T) {
	var out bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&out, nil))
	pcs := captureCallers()
	logSlowTx(logger, 1500*time.Millisecond, pcs)
	line := out.String()
	for _, want := range []string{"level=WARN", `msg="slow write transaction"`, "held=1.5s", "caller=", "TestSlowWriteTransactionLogLine"} {
		if !strings.Contains(line, want) {
			t.Fatalf("log line %q lacks %q", line, want)
		}
	}
	if strings.Count(line, "\n") != 1 {
		t.Fatalf("log output %q is not one line", line)
	}
}

func TestOpenReportsThroughTheDefaultLogger(t *testing.T) {
	var out bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&out, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	if slowTxThreshold != time.Second {
		t.Fatalf("threshold = %v, want 1s", slowTxThreshold)
	}
	watch := defaultTxWatch()
	watch.report(2*time.Second, captureCallers())
	if !strings.Contains(out.String(), "slow write transaction") {
		t.Fatalf("default logger got %q", out.String())
	}
}

func captureCallers() []uintptr {
	buf := make([]uintptr, slowTxDepth)
	return buf[:runtime.Callers(2, buf)]
}
