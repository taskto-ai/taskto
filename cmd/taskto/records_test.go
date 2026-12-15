package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/mcpserver"
	"taskto.ai/taskto/internal/recordstore"
)

type recordsServer struct {
	db    *sql.DB
	url   string
	space int64
}

func newRecordsServer(t *testing.T) recordsServer {
	t.Helper()
	ctx := context.Background()
	sqlDB, err := db.Open(ctx, filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if _, err := dbtest.Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	scalar := func(q string, args ...any) int64 {
		t.Helper()
		var v int64
		if err := sqlDB.QueryRow(q, args...).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	ws := scalar(`INSERT INTO workspaces (name) VALUES ('One') RETURNING id`)
	var users [2]int64
	for i, name := range []string{"alice", "bob"} {
		users[i] = scalar(`INSERT INTO users (email, name, password_hash) VALUES (?, ?, 'x') RETURNING id`, name+"@example.com", name)
		scalar(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member') RETURNING user_id`, ws, users[i])
		sum := sha256.Sum256([]byte(auth.AccessTokenPrefix + name))
		scalar(`INSERT INTO access_tokens (user_id, workspace_id, name, token_hash) VALUES (?, ?, 'cli', ?) RETURNING id`,
			users[i], ws, hex.EncodeToString(sum[:]))
	}
	spaces := access.New(sqlDB, nil)
	tools := agenttools.New(agenttools.Options{DB: sqlDB, Access: spaces, RecordStore: recordstore.New(sqlDB, spaces)})
	accounts := auth.New(sqlDB, auth.Options{HashParams: auth.Params{Memory: 64, Time: 1, Threads: 1}})
	srv := httptest.NewServer(mcpserver.New("test", accounts, tools))
	t.Cleanup(srv.Close)
	return recordsServer{
		db: sqlDB, url: srv.URL,
		space: scalar(`SELECT id FROM spaces WHERE workspace_id = ? AND owner_id = ?`, ws, users[0]),
	}
}

func (s recordsServer) run(t *testing.T, who, stdin string, args ...string) (string, error) {
	t.Helper()
	env := map[string]string{"TASKTO_URL": s.url, "TASKTO_TOKEN": auth.AccessTokenPrefix + who}
	var out, errOut bytes.Buffer
	err := runRecords(context.Background(), args, func(k string) string { return env[k] }, strings.NewReader(stdin), &out, &errOut)
	return out.String(), err
}

func (s recordsServer) ok(t *testing.T, stdin string, args ...string) map[string]any {
	t.Helper()
	out, err := s.run(t, "alice", stdin, args...)
	if err != nil {
		t.Fatalf("%v: %v", args, err)
	}
	var v map[string]any
	if err := json.Unmarshal([]byte(out), &v); err != nil {
		t.Fatalf("%v: %q: %v", args, out, err)
	}
	return v
}

func TestTheRecordsCommandSavesAndReadsAsThePersonWithItsVia(t *testing.T) {
	s := newRecordsServer(t)
	space := fmt.Sprint(s.space)
	s.ok(t, `{"fields": {"name": {"type": "string", "required": true}, "amount": {"type": "integer"}}, "scope": "own"}`,
		"declare", "-space", space, "-name", "payments", "-declaration", "-")
	for i, name := range []string{"rent", "power", "water"} {
		s.ok(t, "", "create", "-space", space, "-collection", "payments", "-key", name,
			"-fields", fmt.Sprintf(`{"name": %q, "amount": %d}`, name, (i+1)*100))
	}
	again := s.ok(t, "", "create", "-space", space, "-collection", "payments", "-key", "rent", "-fields", `{"name": "rent", "amount": 100}`)
	page := s.ok(t, "", "list", "-space", space, "-collection", "payments", "-filters", `[{"field": "amount", "op": ">=", "value": 200}]`)
	if page["count"] != float64(2) {
		t.Fatalf("page = %v", page)
	}
	updated := s.ok(t, "", "update", "-space", space, "-collection", "payments", "-id", fmt.Sprint(again["id"]),
		"-version", "1", "-fields", `{"amount": 110}`)
	if updated["version"] != float64(2) {
		t.Fatalf("updated = %v", updated)
	}
	var records, cli int64
	if err := s.db.QueryRow(`SELECT (SELECT count(*) FROM records), (SELECT count(*) FROM record_history WHERE via = 'cli')`).Scan(&records, &cli); err != nil {
		t.Fatal(err)
	}
	if records != 3 || cli != 4 {
		t.Fatalf("%d records, %d history rows via cli", records, cli)
	}
	if _, err := s.run(t, "bob", "", "list", "-space", space, "-collection", "payments"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("bob listed alice's records: %v", err)
	}
	if _, err := s.run(t, "nobody", "", "collections", "-space", space); err == nil {
		t.Fatal("an unknown token was let in")
	}
}

func TestTheRecordsCommandChecksItsFlagsBeforeItCalls(t *testing.T) {
	s := newRecordsServer(t)
	for _, args := range [][]string{
		{"drop"},
		{"create", "-space", "1", "-collection", "c", "-fields", "{}"},
		{"create", "-space", "1", "-collection", "c", "-key", "k", "-fields", "{nope"},
		{"get", "-space", "1", "-collection", "c", "-id", "1", "extra"},
	} {
		if _, err := s.run(t, "alice", "", args...); err == nil {
			t.Errorf("%v was accepted", args)
		}
	}
}
