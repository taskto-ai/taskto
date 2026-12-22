package audit_test

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/audit/audittest"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
)

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]byte(nil), b.buf.Bytes()...)
}

type mirrored struct {
	path   string
	db     *sql.DB
	out    *syncBuffer
	mirror *audit.Mirror
	ws     int64
	admin  int64
}

func openAt(t *testing.T, path string) *sql.DB {
	t.Helper()
	sqlDB, err := db.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	return sqlDB
}

func prepare(t *testing.T) *mirrored {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), db.FileName)
	sqlDB := openAt(t, path)
	if _, err := dbtest.Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	m := &mirrored{path: path, db: sqlDB, out: &syncBuffer{}}
	m.ws = exec(t, sqlDB, `INSERT INTO workspaces (name) VALUES ('Home')`)
	m.admin = exec(t, sqlDB, `INSERT INTO users (email, name, password_hash) VALUES ('admin@example.com', 'Admin', 'argon-hash-9f8e7d6c')`)
	exec(t, sqlDB, `INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, m.ws, m.admin)
	return m
}

func (m *mirrored) start(t *testing.T, opts ...audit.MirrorOption) {
	t.Helper()
	opts = append([]audit.MirrorOption{audit.WithMirrorInterval(5 * time.Millisecond)}, opts...)
	mirror, err := audit.StartMirror(context.Background(), m.db, m.out, opts...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mirror.Close)
	m.mirror = mirror
}

func startMirrored(t *testing.T) *mirrored {
	t.Helper()
	m := prepare(t)
	m.start(t)
	return m
}

func parse(t *testing.T, raw []byte) []map[string]any {
	t.Helper()
	var all []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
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

func (m *mirrored) lines(t *testing.T) []map[string]any {
	t.Helper()
	m.mirror.Close()
	return parse(t, m.out.Bytes())
}

func (m *mirrored) eventually(t *testing.T, want int) []map[string]any {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if got := parse(t, m.out.Bytes()); len(got) >= want {
			return got
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("fewer than %d lines after 5s: %s", want, m.out.Bytes())
	return nil
}

func (m *mirrored) ctx() context.Context {
	return audit.WithClient(audit.WithActor(context.Background(), m.admin), "203.0.113.7")
}

func (m *mirrored) event(target int64) audit.Event {
	return audit.Event{Workspace: m.ws, Action: audit.InviteEmailed, TargetType: audit.TargetInvite, Target: target}
}

func settle() { time.Sleep(60 * time.Millisecond) }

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
		t.Fatalf("%d lines, want 3: %s", len(got), m.out.Bytes())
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
	if err := audit.Record(m.ctx(), tx, m.event(1)); err != nil {
		t.Fatal(err)
	}
	settle()
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	audit.Log(m.ctx(), m.db, m.event(2))
	got := m.lines(t)
	if len(got) != 1 || got[0]["target_id"] != float64(2) {
		t.Fatalf("lines = %v, want only the event of the committed write", got)
	}
}

func TestMirrorWritesAnEventRolledBackToASavepointOnceAndOnlyTheKeptOne(t *testing.T) {
	m := startMirrored(t)
	ctx := context.Background()
	conn, err := m.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for _, stmt := range []string{`BEGIN IMMEDIATE`, `SAVEPOINT inner`} {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}
	if err := audit.Record(m.ctx(), conn, m.event(1)); err != nil {
		t.Fatal(err)
	}
	settle()
	if _, err := conn.ExecContext(ctx, `ROLLBACK TO inner`); err != nil {
		t.Fatal(err)
	}
	if err := audit.Record(m.ctx(), conn, m.event(2)); err != nil {
		t.Fatal(err)
	}
	settle()
	if _, err := conn.ExecContext(ctx, `COMMIT`); err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	audit.Log(m.ctx(), m.db, m.event(3))
	got := m.lines(t)
	if len(got) != 2 || got[0]["target_id"] != float64(2) || got[1]["target_id"] != float64(3) {
		t.Fatalf("lines = %v, want the kept event and the later one, once each", got)
	}
	if got[0]["id"] == got[1]["id"] {
		t.Fatalf("two lines with the id %v", got[0]["id"])
	}
}

func TestMirrorWritesAnEventOfAnotherConnectionToTheSameFile(t *testing.T) {
	m := startMirrored(t)
	other := openAt(t, m.path)
	audit.Log(m.ctx(), other, m.event(7))
	got := m.eventually(t, 1)
	if len(got) != 1 || got[0]["target_id"] != float64(7) {
		t.Fatalf("lines = %v, want the event of the other connection", got)
	}
}

func TestMirrorStartsAfterTheEventsThatAreAlreadyThere(t *testing.T) {
	m := prepare(t)
	audit.Log(m.ctx(), m.db, m.event(1))
	m.start(t)
	audit.Log(m.ctx(), m.db, m.event(2))
	got := m.lines(t)
	if len(got) != 1 || got[0]["target_id"] != float64(2) {
		t.Fatalf("lines = %v, want only the event written after the start", got)
	}
}

func TestMirrorWritesEveryEventOfConcurrentWritersOnceInOrder(t *testing.T) {
	m := prepare(t)
	m.start(t, audit.WithMirrorInterval(time.Millisecond))
	others := []*sql.DB{m.db, openAt(t, m.path), openAt(t, m.path), openAt(t, m.path)}
	var wg sync.WaitGroup
	for w, conn := range others {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 40 {
				if i%2 == 0 {
					audit.Log(m.ctx(), conn, m.event(int64(w*100+i)))
					continue
				}
				tx, err := conn.Begin()
				if err != nil {
					t.Error(err)
					return
				}
				if err := audit.Record(m.ctx(), tx, m.event(int64(w*100+i))); err != nil {
					t.Error(err)
				}
				if err := tx.Commit(); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	got := m.lines(t)
	var ids []float64
	rows, err := m.db.Query(`SELECT id FROM audit_events ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var id float64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	var lineIDs []float64
	for _, line := range got {
		lineIDs = append(lineIDs, line["id"].(float64))
	}
	if len(ids) != 160 || !reflect.DeepEqual(ids, lineIDs) {
		t.Fatalf("the table has %d events and the mirror wrote ids %v, want every id once in order", len(ids), lineIDs)
	}
}

type flakyWriter struct {
	mu       sync.Mutex
	failures int
	out      bytes.Buffer
}

func (w *flakyWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.failures > 0 {
		w.failures--
		return 0, errors.New("the output is gone for now")
	}
	return w.out.Write(p)
}

func TestMirrorRetriesALineItCouldNotWriteInsteadOfDroppingIt(t *testing.T) {
	m := prepare(t)
	w := &flakyWriter{failures: 3}
	mirror, err := audit.StartMirror(context.Background(), m.db, w, audit.WithMirrorInterval(5*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mirror.Close)
	audit.Log(m.ctx(), m.db, m.event(1))
	audit.Log(m.ctx(), m.db, m.event(2))
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		w.mu.Lock()
		n := strings.Count(w.out.String(), "\n")
		w.mu.Unlock()
		if n >= 2 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	mirror.Close()
	got := parse(t, w.out.Bytes())
	if len(got) != 2 || got[0]["target_id"] != float64(1) || got[1]["target_id"] != float64(2) {
		t.Fatalf("lines = %v, want both events once, in order", got)
	}
}

type blockedWriter struct {
	release chan struct{}
}

func (w *blockedWriter) Write(p []byte) (int, error) {
	<-w.release
	return len(p), nil
}

func TestMirrorCloseReturnsWithinItsBoundWhenTheOutputBlocks(t *testing.T) {
	m := prepare(t)
	w := &blockedWriter{release: make(chan struct{})}
	t.Cleanup(func() { close(w.release) })
	mirror, err := audit.StartMirror(context.Background(), m.db, w,
		audit.WithMirrorInterval(5*time.Millisecond), audit.WithMirrorCloseTimeout(100*time.Millisecond))
	if err != nil {
		t.Fatal(err)
	}
	audit.Log(m.ctx(), m.db, m.event(1))
	settle()
	closed := make(chan struct{})
	go func() {
		mirror.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("Close did not return while the output was blocked")
	}
}

func TestMirrorOfAnEventWithNoWorkspaceHasItsActorIDAndNoActorName(t *testing.T) {
	m := startMirrored(t)
	audit.Log(m.ctx(), m.db, audit.Event{Action: audit.InviteEmailed, TargetType: audit.TargetInvite, Target: 5})
	got := m.lines(t)
	if len(got) != 1 {
		t.Fatalf("lines = %v", got)
	}
	if got[0]["actor_id"] != float64(m.admin) {
		t.Errorf("actor_id = %v, want %d", got[0]["actor_id"], m.admin)
	}
	if actor, present := got[0]["actor"]; !present || actor != nil {
		t.Errorf("actor = %v, present %v, want null", actor, present)
	}
}
