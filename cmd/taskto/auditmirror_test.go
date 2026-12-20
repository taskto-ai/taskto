package main

import (
	"bytes"
	"context"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
)

type auditMirrorBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *auditMirrorBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *auditMirrorBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func mirrorRun(t *testing.T, args []string) (lines string, goroutinesBefore, goroutinesDuring int) {
	t.Helper()
	ctx := context.Background()
	cfg, err := config.Load(args, func(string) string { return "" }, nil)
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, err := db.Open(ctx, filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if _, err := dbtest.Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	res, err := sqlDB.Exec(`INSERT INTO workspaces (name) VALUES ('Home')`)
	if err != nil {
		t.Fatal(err)
	}
	ws, _ := res.LastInsertId()
	goroutinesBefore = runtime.NumGoroutine()
	out := &auditMirrorBuffer{}
	stop, err := startAuditMirror(ctx, cfg, sqlDB, out)
	if err != nil {
		t.Fatal(err)
	}
	goroutinesDuring = runtime.NumGoroutine()
	audit.Log(ctx, sqlDB, audit.Event{Workspace: ws, Action: audit.InviteEmailed, TargetType: audit.TargetInvite, Target: 1})
	time.Sleep(50 * time.Millisecond)
	stop()
	return out.String(), goroutinesBefore, goroutinesDuring
}

func TestTheAuditMirrorIsOffByDefaultWithNoOutputAndNoPoller(t *testing.T) {
	cfg, err := config.Load(nil, func(string) string { return "" }, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AuditLogStdout {
		t.Fatal("audit_log_stdout is on by default")
	}
	lines, before, during := mirrorRun(t, nil)
	if lines != "" {
		t.Fatalf("a server with the mirror off wrote %q", lines)
	}
	if during > before {
		t.Fatalf("a server with the mirror off started %d goroutines", during-before)
	}
}

func TestTheAuditMirrorWritesTheEventsOfAServerThatHasItOn(t *testing.T) {
	lines, before, during := mirrorRun(t, []string{"-audit-log-stdout"})
	if got := strings.Count(lines, "\n"); got != 1 || !strings.HasPrefix(lines, `{"msg":"audit",`) {
		t.Fatalf("lines = %q, want one audit line", lines)
	}
	if during <= before {
		t.Fatal("the mirror started no poller")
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
