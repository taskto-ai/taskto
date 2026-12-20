package main

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"

	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
)

func notifiedOf(t *testing.T, observed bool) int64 {
	t.Helper()
	ctx := context.Background()
	observer := audit.NewObserver()
	sqlDB, err := openDatabase(ctx, filepath.Join(t.TempDir(), db.FileName), observed, observer)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if _, err := dbtest.Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	var notified atomic.Int64
	observer.Notify(func(ids []int64) { notified.Add(int64(len(ids))) })
	res, err := sqlDB.Exec(`INSERT INTO workspaces (name) VALUES ('Home')`)
	if err != nil {
		t.Fatal(err)
	}
	ws, _ := res.LastInsertId()
	audit.Log(ctx, sqlDB, audit.Event{Workspace: ws, Action: audit.InviteEmailed, TargetType: audit.TargetInvite, Target: 1})
	return notified.Load()
}

func TestTheAuditMirrorIsOffByDefault(t *testing.T) {
	cfg, err := config.Load(nil, func(string) string { return "" }, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AuditLogStdout {
		t.Fatal("audit_log_stdout is on by default")
	}
	if n := notifiedOf(t, cfg.AuditLogStdout); n != 0 {
		t.Fatalf("a server with the mirror off told the observer of %d events", n)
	}
}

func TestTheAuditMirrorSeesCommittedEventsWhenOn(t *testing.T) {
	if n := notifiedOf(t, true); n != 1 {
		t.Fatalf("the observer was told of %d events, want 1", n)
	}
}

func TestTheAuditMirrorHasItsFlagAndVariable(t *testing.T) {
	cfg, err := config.Load([]string{"-audit-log-stdout"}, func(string) string { return "" }, nil)
	if err != nil || !cfg.AuditLogStdout {
		t.Fatalf("-audit-log-stdout: %v, %v", cfg.AuditLogStdout, err)
	}
	cfg, err = config.Load(nil, func(k string) string {
		if k == "TASKTO_AUDIT_LOG_STDOUT" {
			return "true"
		}
		return ""
	}, nil)
	if err != nil || !cfg.AuditLogStdout {
		t.Fatalf("TASKTO_AUDIT_LOG_STDOUT: %v, %v", cfg.AuditLogStdout, err)
	}
}
