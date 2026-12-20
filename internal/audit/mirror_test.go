package audit_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/audit/audittest"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
)

type mirrored struct {
	db     *sql.DB
	out    *bytes.Buffer
	mirror *audit.Mirror
	ws     int64
	admin  int64
}

func startMirrored(t *testing.T) *mirrored {
	t.Helper()
	ctx := context.Background()
	observer := audit.NewObserver()
	sqlDB, err := db.OpenObserved(ctx, filepath.Join(t.TempDir(), db.FileName), observer)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if _, err := dbtest.Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	m := &mirrored{db: sqlDB, out: &bytes.Buffer{}}
	m.ws = exec(t, sqlDB, `INSERT INTO workspaces (name) VALUES ('Home')`)
	m.admin = exec(t, sqlDB, `INSERT INTO users (email, name, password_hash) VALUES ('admin@example.com', 'Admin', 'argon-hash-9f8e7d6c')`)
	exec(t, sqlDB, `INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, m.ws, m.admin)
	m.mirror = audit.StartMirror(sqlDB, observer, m.out)
	return m
}

func (m *mirrored) lines(t *testing.T) []map[string]any {
	t.Helper()
	m.mirror.Close()
	var all []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(m.out.String()), "\n") {
		if line == "" {
			continue
		}
		var v map[string]any
		if err := json.Unmarshal([]byte(line), &v); err != nil {
			t.Fatalf("not one JSON object: %q: %v", line, err)
		}
		all = append(all, v)
	}
	return all
}

func (m *mirrored) ctx() context.Context {
	return audit.WithClient(audit.WithActor(context.Background(), m.admin), "203.0.113.7")
}

func TestMirrorWritesOneLineForEachCommittedEventWithTheExportsFields(t *testing.T) {
	m := startMirrored(t)
	tx, err := m.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := audit.Record(m.ctx(), tx, audit.Event{Workspace: m.ws, Action: audit.InviteCreated, TargetType: audit.TargetInvite, Target: 3,
		Details: audit.Details{"email": "new@example.com", "role": "member"}}); err != nil {
		t.Fatal(err)
	}
	if err := audit.Record(m.ctx(), tx, audit.Event{Workspace: m.ws, Action: audit.MemberDisabled, TargetType: audit.TargetUser, Target: m.admin,
		TargetCreated: "2026-01-02T03:04:05.000Z", Details: audit.Details{"logins_ended": 2}}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	audit.Log(m.ctx(), m.db, audit.Event{Workspace: m.ws, Action: audit.InviteEmailed, TargetType: audit.TargetInvite, Target: 3})

	got := m.lines(t)
	if len(got) != 3 {
		t.Fatalf("%d lines, want 3: %s", len(got), m.out.String())
	}
	plan, err := audit.PlanExport(context.Background(), m.db, m.ws, audit.Query{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	var exported []map[string]any
	err = audit.StreamExport(context.Background(), m.db, plan, func(e audit.Entry) error {
		raw, err := json.Marshal(e)
		if err != nil {
			return err
		}
		var v map[string]any
		if err := json.Unmarshal(raw, &v); err != nil {
			return err
		}
		exported = append(exported, v)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(exported) != 3 {
		t.Fatalf("the export has %d events, want 3", len(exported))
	}
	for i, line := range got {
		if line["msg"] != "audit" {
			t.Errorf("line %d: msg = %v, want audit", i, line["msg"])
		}
		delete(line, "msg")
		if !reflect.DeepEqual(line, exported[i]) {
			t.Errorf("line %d is not the export's record:\n mirror: %v\n export: %v", i, line, exported[i])
		}
	}
	actor, _ := got[0]["actor"].(map[string]any)
	if got[0]["client_addr"] != "203.0.113.7" || actor["email"] != "admin@example.com" {
		t.Errorf("the first line = %v", got[0])
	}
}

func TestMirrorNeverWritesWhatTheExportWithholds(t *testing.T) {
	m := startMirrored(t)
	audit.Log(m.ctx(), m.db, audit.Event{Workspace: m.ws, Action: audit.InviteCreated, TargetType: audit.TargetInvite, Target: 1,
		Details: audit.Details{"email": "new@example.com", "role": "member"}})
	audit.Log(m.ctx(), m.db, audit.Event{Workspace: m.ws, Action: audit.MemberRoleChanged, TargetType: audit.TargetUser, Target: m.admin,
		Details: audit.Details{"from": "member", "to": "admin"}})
	if n := len(m.lines(t)); n != 2 {
		t.Fatalf("%d lines, want 2", n)
	}
	audittest.NoSecretsIn(t, m.out.Bytes(), map[string]string{
		"stored digest": "argon-hash-9f8e7d6c",
	})
}

func TestMirrorSkipsATransactionThatRollsBack(t *testing.T) {
	m := startMirrored(t)
	tx, err := m.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := audit.Record(m.ctx(), tx, audit.Event{Workspace: m.ws, Action: audit.InviteEmailed, TargetType: audit.TargetInvite, Target: 1}); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	audit.Log(m.ctx(), m.db, audit.Event{Workspace: m.ws, Action: audit.InviteEmailed, TargetType: audit.TargetInvite, Target: 2})
	got := m.lines(t)
	if len(got) != 1 || got[0]["target_id"] != float64(2) {
		t.Fatalf("lines = %v, want only the event of the committed write", got)
	}
}

func TestMirrorSkipsAnEventRolledBackToASavepoint(t *testing.T) {
	m := startMirrored(t)
	ctx := context.Background()
	conn, err := m.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for _, stmt := range []string{`BEGIN`, `SAVEPOINT inner`} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	if err := audit.Record(m.ctx(), conn, audit.Event{Workspace: m.ws, Action: audit.InviteEmailed, TargetType: audit.TargetInvite, Target: 1}); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `ROLLBACK TO inner`); err != nil {
		t.Fatal(err)
	}
	if err := audit.Record(m.ctx(), conn, audit.Event{Workspace: m.ws, Action: audit.InviteEmailed, TargetType: audit.TargetInvite, Target: 2}); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
		t.Fatal(err)
	}
	got := m.lines(t)
	if len(got) != 1 || got[0]["target_id"] != float64(2) {
		t.Fatalf("lines = %v, want one line, for the event that was kept", got)
	}
}
