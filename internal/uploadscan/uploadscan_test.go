package uploadscan

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit/audittest"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/secretscan"
)

type world struct {
	t     *testing.T
	db    *sql.DB
	svc   *Service
	ws    int64
	other int64
	ann   int64
	bob   int64
}

func newWorld(t *testing.T) *world {
	t.Helper()
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if _, err := dbtest.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	w := &world{t: t, db: d, svc: New(d)}
	w.ann = w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('ann@example.com', 'Ann', 'x') RETURNING id`)
	w.bob = w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('bob@example.com', 'Bob', 'x') RETURNING id`)
	w.ws = w.scalar(`INSERT INTO workspaces (name) VALUES ('One') RETURNING id`)
	w.other = w.scalar(`INSERT INTO workspaces (name) VALUES ('Two') RETURNING id`)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, w.ws, w.ann)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, w.ws, w.bob)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, w.other, w.bob)
	return w
}

func (w *world) scalar(q string, args ...any) int64 {
	w.t.Helper()
	var v int64
	if err := w.db.QueryRow(q, args...).Scan(&v); err != nil {
		w.t.Fatal(err)
	}
	return v
}

func (w *world) exec(q string, args ...any) {
	w.t.Helper()
	if _, err := w.db.Exec(q, args...); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) audits() int64 {
	return w.scalar(`SELECT count(*) FROM audit_events WHERE action = 'upload_scan_changed'`)
}

func TestTheModeIsOffByDefaultAndPerWorkspace(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	if mode, err := w.svc.Mode(ctx, w.ws); err != nil || mode != secretscan.Off {
		t.Fatalf("default = %q %v", mode, err)
	}
	if _, err := w.svc.Set(ctx, w.ws, w.ann, "block"); err != nil {
		t.Fatal(err)
	}
	if mode, _ := w.svc.Mode(ctx, w.ws); mode != secretscan.Block {
		t.Fatalf("mode = %q", mode)
	}
	if mode, _ := w.svc.Mode(ctx, w.other); mode != secretscan.Off {
		t.Fatalf("another workspace = %q", mode)
	}
}

func TestOnlyAnAdminOfThatWorkspaceChangesItAndARefusalRecordsNothing(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	for name, call := range map[string]func() error{
		"a member":           func() error { _, err := w.svc.Set(ctx, w.ws, w.bob, "warn"); return err },
		"an admin elsewhere": func() error { _, err := w.svc.Set(ctx, w.ws, w.bob+100, "warn"); return err },
		"a bad mode":         func() error { _, err := w.svc.Set(ctx, w.ws, w.ann, "on"); return err },
	} {
		var api *apierr.Error
		if err := call(); !errors.As(err, &api) {
			t.Fatalf("%s: err = %v", name, err)
		}
	}
	if _, err := w.svc.Set(ctx, w.ws, w.bob, "warn"); err == nil {
		t.Fatal("a member of workspace one set it")
	}
	if mode, _ := w.svc.Mode(ctx, w.ws); mode != secretscan.Off || w.audits() != 0 {
		t.Fatalf("mode %q, %d audit rows", mode, w.audits())
	}
}

func TestAChangeIsAuditedWithFromAndToInTheSameTransactionAndNothingElse(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	for _, mode := range []string{"warn", "warn", "block", "off"} {
		if _, err := w.svc.Set(ctx, w.ws, w.ann, mode); err != nil {
			t.Fatal(err)
		}
	}
	if got := w.audits(); got != 3 {
		t.Fatalf("%d audit rows", got)
	}
	var details string
	if err := w.db.QueryRow(`SELECT details FROM audit_events WHERE action = 'upload_scan_changed' ORDER BY id DESC LIMIT 1`).Scan(&details); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(details, `"from":"block"`) || !strings.Contains(details, `"to":"off"`) {
		t.Fatalf("details = %s", details)
	}
	w.exec(`DROP TABLE audit_events`)
	if _, err := w.svc.Set(ctx, w.ws, w.ann, "block"); err == nil {
		t.Fatal("a change was saved with no audit row")
	}
	if mode, _ := w.svc.Mode(ctx, w.ws); mode != secretscan.Off {
		t.Fatalf("mode = %q after a failed audit", mode)
	}
}

func TestNoFindingOrPathReachesTheAuditLog(t *testing.T) {
	w := newWorld(t)
	if _, err := w.svc.Set(context.Background(), w.ws, w.ann, "block"); err != nil {
		t.Fatal(err)
	}
	audittest.NoSecrets(t, w.db, map[string]string{"a kind": "aws_access_key", "a path": "notes.md"})
}
