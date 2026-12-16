package vault

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/serverkey"
)

const canary = "synthetic-workspace-value"

type roundTrip func(*http.Request) (*http.Response, error)

func (fn roundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return fn(req) }

func runSQL(t *testing.T, d *sql.DB, q string, args ...any) {
	t.Helper()
	if _, err := d.ExecContext(t.Context(), q, args...); err != nil {
		t.Fatal(err)
	}
}

func testConnector(t *testing.T) *Connectors {
	d, err := db.Open(t.Context(), filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if _, err := dbtest.Migrate(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	key, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		"INSERT INTO workspaces(id,name) VALUES (1,'One')",
		"INSERT INTO users(id,name,email,password_hash) VALUES (1,'One','one@example.org','x'),(2,'Two','two@example.org','x')",
		"INSERT INTO memberships(workspace_id,user_id,role) VALUES(1,1,'member'),(1,2,'admin')",
		"INSERT INTO conversations(id,agent_id,owner_id,workspace_id) VALUES(1,11,1,1),(2,12,2,1)",
	} {
		runSQL(t, d, q)
	}
	b := binding{Name: "SYNC", Endpoint: "https://example.org/mcp", Header: "bearer", Tool: "sync", Source: "local"}
	sealed, err := key.Seal([]byte(canary), b.associated(1))
	if err != nil {
		t.Fatal(err)
	}
	runSQL(t, d, "INSERT INTO workspace_keys(id,workspace_id,name,endpoint,tool,header,source,sealed) VALUES(1,1,?,?,?,?,?,?)", b.Name, b.Endpoint, b.Tool, b.Header, b.Source, sealed)
	runSQL(t, d, "INSERT INTO workspace_key_users VALUES(1,1,1)")
	return NewConnectors(d, key, egress.MustParse("public"), "container")
}

func ack(id int) *http.Response {
	body := `{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":"2025-06-18"}}`
	status := 200
	switch id {
	case 2:
		body = ""
		status = 202
	case 3:
		body = `{"jsonrpc":"2.0","id":2,"result":{"content":[{"type":"text","text":"` + canary + `"}]}}`
	}
	return &http.Response{StatusCode: status, Header: http.Header{"Content-Type": {"application/json"}, "Mcp-Session-Id": {"synthetic-session"}}, Body: io.NopCloser(strings.NewReader(body))}
}

func TestOnlyServerAppliesKeyToBoundAction(t *testing.T) {
	s := testConnector(t)
	calls := 0
	s.client.Transport = roundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		data, err := io.ReadAll(r.Body)
		if err != nil || strings.Contains(string(data), canary) || r.URL.String() != "https://example.org/mcp" || r.Header.Get("Authorization") != "Bearer "+canary || r.Header.Get("X-API-Key") != "" {
			t.Fatal("wrong destination, credential or body")
		}
		if calls > 1 && r.Header.Get("Mcp-Session-Id") != "synthetic-session" {
			t.Fatal("missing MCP session")
		}
		if calls == 3 && (!strings.Contains(string(data), `"name":"sync"`) || !strings.Contains(string(data), `"arguments":{"message":"ok"}`)) {
			t.Fatal("unexpected call")
		}
		return ack(calls), nil
	})
	ctx := t.Context()
	if len(s.List(ctx, 1, 2, 2)) != 0 || len(s.List(ctx, 2, 1, 1)) != 0 || len(s.List(ctx, 1, 1, 2)) != 0 {
		t.Fatal("ungranted listing")
	}
	a := s.List(ctx, 1, 1, 1)[0]
	encoded, err := json.Marshal(a)
	if err != nil || string(encoded) != `{"Name":"team_1_SYNC"}` {
		t.Fatal("agent metadata leaked")
	}
	if !a.Run(ctx, json.RawMessage(`{"message":"ok"}`), func() bool { return true }) || calls != 3 {
		t.Fatal("no acknowledgement")
	}
	runSQL(t, s.db, "UPDATE workspace_keys SET endpoint='https://other.example.org' WHERE id=1")
	if a.Run(ctx, nil, func() bool { return true }) || calls != 3 {
		t.Fatal("key could move between endpoints")
	}
}

func TestRecheckBetweenConnectorRequests(t *testing.T) {
	for label, q := range map[string]string{
		"revoked":    "DELETE FROM workspace_key_users",
		"left":       "DELETE FROM memberships WHERE user_id=1",
		"disabled":   "UPDATE users SET disabled_at='2026-01-01' WHERE id=1",
		"viewer":     "INSERT INTO conversation_members(conversation_id,user_id,role) VALUES(1,2,'viewer')",
		"archived":   "UPDATE conversations SET archived_at='2026-01-01' WHERE id=1",
		"turn ended": "",
	} {
		t.Run(label, func(t *testing.T) {
			s := testConnector(t)
			calls := 0
			live := true
			s.client.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
				calls++
				if calls == 2 {
					if q == "" {
						live = false
					} else {
						runSQL(t, s.db, q)
					}
				}
				return ack(calls), nil
			})
			a := s.List(t.Context(), 1, 1, 1)[0]
			if a.Run(t.Context(), nil, func() bool { return live }) || calls != 2 {
				t.Fatal("action ran after authorization ended")
			}
			if q != "" && len(s.List(t.Context(), 1, 1, 1)) != 0 {
				t.Fatal("action remained visible")
			}
		})
	}
}

func TestConnectorRejectsRedirectAndPrivateAddresses(t *testing.T) {
	s := testConnector(t)
	transport := s.client.Transport.(*http.Transport)
	for _, addr := range []string{"127.0.0.1:443", "10.0.0.7:443", "169.254.169.254:443", "[::1]:443"} {
		if _, err := transport.DialContext(t.Context(), "tcp", addr); !errors.Is(err, egress.ErrRefused) {
			t.Fatal("address not blocked")
		}
	}
	calls := 0
	s.client.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
		calls++
		r := ack(1)
		r.StatusCode = 307
		r.Header.Set("Location", "https://other.example.org")
		return r, nil
	})
	if s.List(t.Context(), 1, 1, 1)[0].Run(t.Context(), nil, func() bool { return true }) || calls != 1 {
		t.Fatal("followed redirect")
	}
}
func TestConnectorStatusOnly(t *testing.T) {
	for _, bad := range []string{`{"jsonrpc":"2.0","id":2,"error":{"message":"bad"}}`, `{"jsonrpc":"2.0","id":1,"result":{"content":[]}}`, `{"jsonrpc":"2.0","id":2,"result":null}`, strings.Repeat("a", 257<<10)} {
		if _, ok := response(strings.NewReader(bad), "application/json", 2); ok {
			t.Fatal("accepted invalid reply")
		}
	}
	s := testConnector(t)
	calls := 0
	s.client.Transport = roundTrip(func(*http.Request) (*http.Response, error) {
		calls++
		if calls < 3 {
			return ack(calls), nil
		}
		return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader("data: " + `{"jsonrpc":"2.0","id":2,"result":{"isError":true,"content":[]}}` + "\n\n"))}, nil
	})
	if s.List(context.Background(), 1, 1, 1)[0].Run(t.Context(), nil, func() bool { return true }) || calls != 3 {
		t.Fatal("accepted tool error")
	}
}
