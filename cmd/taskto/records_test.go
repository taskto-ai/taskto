package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentpolicy"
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
	tools := agenttools.New(agenttools.Options{DB: sqlDB, Access: spaces, RecordStore: recordstore.New(sqlDB, spaces), Policy: agentpolicy.New(sqlDB)})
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
	if _, err := s.run(t, "alice", "", "create", "-space", space, "-collection", "payments", "-key", "", "-fields", `{"name": "keyless"}`); err == nil || !strings.Contains(err.Error(), "client_key") {
		t.Fatalf("a create with an empty key: %v", err)
	}
	first := s.ok(t, "", "list", "-space", space, "-collection", "payments", "-sort", "amount", "-desc", "-limit", "2")
	next, _ := first["next"].(string)
	rest := s.ok(t, "", "list", "-space", space, "-collection", "payments", "-sort", "amount", "-desc", "-limit", "2", "-cursor", next)
	if names := recordNames(first, rest); names != "water,power,rent" || next == "" || rest["next"] != nil {
		t.Fatalf("pages = %s, next %q then %v", names, next, rest["next"])
	}
	page := s.ok(t, "", "list", "-space", space, "-collection", "payments", "-filters", `[{"field": "amount", "op": ">=", "value": 200}]`)
	if page["count"] != float64(2) {
		t.Fatalf("page = %v", page)
	}
	updated := s.ok(t, "", "update", "-space", space, "-collection", "payments", "-id", fmt.Sprintf("%.0f", again["id"]),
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
	if got := s.ok(t, "", "collections", "-space", space); len(got["collections"].([]any)) != 1 {
		t.Fatalf("collections = %v", got)
	}
	id := fmt.Sprintf("%.0f", again["id"])
	if got := s.ok(t, "", "get", "-space", space, "-collection", "payments", "-id", id); got["version"] != float64(2) {
		t.Fatalf("get = %v", got)
	}
	if got := s.ok(t, "", "delete", "-space", space, "-collection", "payments", "-id", id, "-version", "2"); got["deleted"] != again["id"] {
		t.Fatalf("delete = %v", got)
	}
	if _, err := s.run(t, "alice", "", "get", "-space", space, "-collection", "payments", "-id", id); err == nil || !strings.Contains(err.Error(), "record_not_found") {
		t.Fatalf("get after delete: %v", err)
	}
	history := s.ok(t, "", "get", "-space", space, "-collection", "payments", "-id", id, "-history")
	if entries := history["history"].([]any); len(entries) != 3 || entries[2].(map[string]any)["via"] != "cli" {
		t.Fatalf("history = %v", history)
	}
	if _, err := s.run(t, "bob", "", "list", "-space", space, "-collection", "payments"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("bob listed alice's records: %v", err)
	}
	if _, err := s.run(t, "nobody", "", "collections", "-space", space); err == nil {
		t.Fatal("an unknown token was let in")
	}
}

func recordNames(pages ...map[string]any) string {
	var names []string
	for _, p := range pages {
		for _, r := range p["records"].([]any) {
			names = append(names, r.(map[string]any)["data"].(map[string]any)["name"].(string))
		}
	}
	return strings.Join(names, ",")
}

type countingTransport struct{ calls atomic.Int32 }

func (c *countingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	c.calls.Add(1)
	return nil, errors.New("not sent")
}

func roundTrip(tr http.RoundTripper, r *http.Request) error {
	resp, err := tr.RoundTrip(r)
	if resp != nil {
		_ = resp.Body.Close()
	}
	return err
}

func TestARedirectFromHTTPSToHTTPOnTheSameHostGetsNoToken(t *testing.T) {
	endpoint, err := recordsEndpoint("https://records.example.com")
	if err != nil {
		t.Fatal(err)
	}
	base := &countingTransport{}
	tr := recordsTransport{token: "secret", endpoint: endpoint, base: base}
	for _, target := range []string{"http://records.example.com/mcp", "https://records.example.com:8443/mcp", "https://other.example.com/mcp"} {
		r := httptest.NewRequest(http.MethodPost, target, nil)
		if err := roundTrip(tr, r); err == nil || !strings.Contains(err.Error(), "refusing") {
			t.Errorf("%s: %v", target, err)
		}
	}
	if base.calls.Load() != 0 {
		t.Fatalf("%d requests went out", base.calls.Load())
	}
	if err := roundTrip(tr, httptest.NewRequest(http.MethodPost, "https://records.example.com/mcp", nil)); err == nil || base.calls.Load() != 1 {
		t.Fatalf("the endpoint itself: %v, %d calls", err, base.calls.Load())
	}
}

func TestTheRecordsCommandSendsItsTokenOnlyToTheServerOverHTTPS(t *testing.T) {
	var leaked atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			leaked.Add(1)
		}
		w.WriteHeader(http.StatusTeapot)
	}))
	t.Cleanup(other.Close)
	redirecting := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", other.URL+mcpserver.Path)
		w.WriteHeader(http.StatusTemporaryRedirect)
	}))
	t.Cleanup(redirecting.Close)
	for _, server := range []string{"http://records.example.com", "ftp://127.0.0.1", "https://someone@records.example.com", redirecting.URL} {
		env := map[string]string{"TASKTO_URL": server, "TASKTO_TOKEN": auth.AccessTokenPrefix + "alice"}
		var out, errOut bytes.Buffer
		err := runRecords(context.Background(), []string{"collections", "-space", "1"}, func(k string) string { return env[k] }, strings.NewReader(""), &out, &errOut)
		if err == nil {
			t.Errorf("%s was accepted", server)
		}
	}
	if leaked.Load() != 0 {
		t.Fatalf("the token reached another host %d times", leaked.Load())
	}
	for _, server := range []string{
		"http://records.example.com", "http://10.0.0.1:8080", "ftp://127.0.0.1", "https://someone@records.example.com", "",
		"https://:8080", "http://127.0.0.1.evil.example", "http://localhost@evil.example", "http://0177.0.0.1:8080",
		"http://127.1:8080", "http://0x7f000001:8080", "http://2130706433:8080",
	} {
		if _, err := recordsEndpoint(server); err == nil {
			t.Errorf("%q was accepted", server)
		}
	}
	for _, server := range []string{"https://records.example.com", "http://localhost:8080", "http://127.0.0.1:8080/", "http://[::1]:8080"} {
		if _, err := recordsEndpoint(server); err != nil {
			t.Errorf("%s: %v", server, err)
		}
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
