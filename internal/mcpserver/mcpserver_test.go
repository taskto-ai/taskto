package mcpserver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentpolicy/policytest"
	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/apps"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/boards"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/integrations"
	"taskto.ai/taskto/internal/knowledge"
	"taskto.ai/taskto/internal/serverkey"
	"taskto.ai/taskto/internal/skills"
)

const (
	tokenA       = auth.AccessTokenPrefix + "fake-token-of-alice-in-one"
	tokenB       = auth.AccessTokenPrefix + "fake-token-of-bob-in-two"
	tokenExpired = auth.AccessTokenPrefix + "fake-token-expired"
)

type fixture struct {
	db             *sql.DB
	tools          *agenttools.Service
	kb             *knowledge.Store
	wsA, wsB       int64
	userA, userB   int64
	spaceA, spaceB int64
	endpoint       http.Handler
	policy         *agentpolicy.Service
	browserTools   []string
	noTokenTools   []string
	definitions    map[string]agenttools.Definition
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	return newFixtureWith(t, nil)
}

func newFixtureWith(t *testing.T, gate agentpolicy.Gate) *fixture {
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
	f := &fixture{db: sqlDB, definitions: map[string]agenttools.Definition{}, policy: policytest.Recording(sqlDB)}
	if gate == nil {
		gate = f.policy
	}
	scalar := func(q string, args ...any) int64 {
		t.Helper()
		var v int64
		if err := sqlDB.QueryRow(q, args...).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	f.wsA = scalar(`INSERT INTO workspaces (name) VALUES ('One') RETURNING id`)
	f.wsB = scalar(`INSERT INTO workspaces (name) VALUES ('Two') RETURNING id`)
	f.userA = scalar(`INSERT INTO users (email, name, password_hash) VALUES ('alice@example.com', 'Alice', 'x') RETURNING id`)
	f.userB = scalar(`INSERT INTO users (email, name, password_hash) VALUES ('bob@example.com', 'Bob', 'x') RETURNING id`)
	for _, m := range []struct{ ws, user int64 }{{f.wsA, f.userA}, {f.wsB, f.userB}} {
		if _, err := sqlDB.Exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, m.ws, m.user); err != nil {
			t.Fatal(err)
		}
	}
	f.spaceA = scalar(`SELECT id FROM spaces WHERE workspace_id = ? AND owner_id = ?`, f.wsA, f.userA)
	f.spaceB = scalar(`SELECT id FROM spaces WHERE workspace_id = ? AND owner_id = ?`, f.wsB, f.userB)
	for _, tk := range []struct {
		raw       string
		ws, user  int64
		name      string
		expiresAt any
	}{
		{tokenA, f.wsA, f.userA, "alice's agent", nil},
		{tokenB, f.wsB, f.userB, "bob's agent", nil},
		{tokenExpired, f.wsA, f.userA, "old", "2000-01-01T00:00:00.000Z"},
	} {
		sum := sha256.Sum256([]byte(tk.raw))
		if _, err := sqlDB.Exec(`INSERT INTO access_tokens (user_id, workspace_id, name, token_hash, expires_at) VALUES (?, ?, ?, ?, ?)`,
			tk.user, tk.ws, tk.name, hex.EncodeToString(sum[:]), tk.expiresAt); err != nil {
			t.Fatal(err)
		}
	}

	spaces := access.New(sqlDB, nil)
	key, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f.kb = knowledge.New(t.TempDir(), knowledge.Options{})
	f.tools = agenttools.New(agenttools.Options{
		DB: sqlDB, Key: key, Access: spaces, Knowledge: f.kb, Boards: boards.New(sqlDB, spaces), Apps: apps.New(sqlDB, spaces),
		Integrations: integrations.NewStore(sqlDB, key), Skills: skills.New(sqlDB, spaces).WithPolicy(gate), Policy: gate,
	})
	accounts := auth.New(sqlDB, auth.Options{HashParams: auth.Params{Memory: 64, Time: 1, Threads: 1}})
	f.endpoint = New("test", accounts, f.tools)
	for _, d := range agenttools.Definitions() {
		f.definitions[d.Name] = d
		if d.ConversationOnly && !d.NoMCP {
			f.browserTools = append(f.browserTools, d.Name)
		}
		if d.NoToken && !d.NoMCP {
			f.noTokenTools = append(f.noTokenTools, d.Name)
		}
	}
	if len(f.browserTools) == 0 || len(f.noTokenTools) == 0 {
		t.Fatal("tools.json has no conversation-only or no-token tools: the listing tests would prove nothing")
	}
	return f
}

func rpc(t *testing.T, h http.Handler, token, method string, params any) *httptest.ResponseRecorder {
	t.Helper()
	msg, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, Path, bytes.NewReader(msg))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	r.Header.Set("MCP-Protocol-Version", "2025-06-18")
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

type listedTool struct {
	Name        string         `json:"name"`
	Meta        map[string]any `json:"_meta"`
	Annotations struct {
		ReadOnlyHint  bool  `json:"readOnlyHint"`
		OpenWorldHint *bool `json:"openWorldHint"`
	} `json:"annotations"`
}

func listTools(t *testing.T, h http.Handler, token string) []listedTool {
	t.Helper()
	rec := rpc(t, h, token, "tools/list", map[string]any{})
	if rec.Code != http.StatusOK {
		t.Fatalf("tools/list = %d %s", rec.Code, rec.Body)
	}
	var reply struct {
		Result struct {
			Tools []listedTool `json:"tools"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || reply.Error != nil {
		t.Fatalf("tools/list reply %s (%v)", rec.Body, err)
	}
	return reply.Result.Tools
}

func names(tools []listedTool) []string {
	out := make([]string, 0, len(tools))
	for _, tl := range tools {
		out = append(out, tl.Name)
	}
	slices.Sort(out)
	return out
}

func callTool(t *testing.T, h http.Handler, token, name string, args map[string]any) (int, bool, string) {
	t.Helper()
	rec := rpc(t, h, token, "tools/call", map[string]any{"name": name, "arguments": args})
	if rec.Code != http.StatusOK {
		return rec.Code, true, rec.Body.String()
	}
	var reply struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil {
		t.Fatalf("%s: reply %s (%v)", name, rec.Body, err)
	}
	if reply.Error != nil {
		return rec.Code, true, "rpc error: " + reply.Error.Message
	}
	if len(reply.Result.Content) != 1 {
		t.Fatalf("%s: reply %s", name, rec.Body)
	}
	return rec.Code, reply.Result.IsError, reply.Result.Content[0].Text
}

func (f *fixture) forTurns(browser bool, authorize Authorize) http.Handler {
	return ForTurns("test", authorize, f.tools, browser)
}

func (f *fixture) callerA(*http.Request) (agenttools.Caller, error) {
	return agenttools.Caller{Workspace: f.wsA, User: f.userA, Conversation: 1}, nil
}

func TestMCPListsNoConversationOnlyTools(t *testing.T) {
	f := newFixture(t)
	var want []string
	for name, d := range f.definitions {
		if !d.ConversationOnly && !d.NoToken && !d.NoMCP && !d.ComputerOnly && !agenttools.IsAppControlTool(name) {
			want = append(want, name)
		}
	}
	slices.Sort(want)
	for _, token := range []string{tokenA, tokenB} {
		got := names(listTools(t, f.endpoint, token))
		if !slices.Equal(got, want) {
			t.Errorf("/mcp lists %v, want %v", got, want)
		}
		for _, name := range slices.Concat(f.browserTools, f.noTokenTools) {
			if slices.Contains(got, name) {
				t.Errorf("/mcp lists the conversation-only tool %s", name)
			}
		}
	}
	for _, name := range slices.Concat(f.browserTools, f.noTokenTools, []string{"write_computer_file"}) {
		if _, refused, text := callTool(t, f.endpoint, tokenA, name, map[string]any{}); !refused || !strings.Contains(text, "unknown tool") {
			t.Errorf("/mcp calls %s: refused %v, %q; want an unknown tool", name, refused, text)
		}
	}
}

func TestForTurnsListsBrowserToolsOnlyWhenOn(t *testing.T) {
	f := newFixture(t)
	mcpTools := names(listTools(t, f.endpoint, tokenA))

	wantOff := slices.Concat(mcpTools, f.noTokenTools, []string{"open_in_app", "run_app_command", "update_my_settings", "update_workspace_settings"})
	slices.Sort(wantOff)
	off := names(listTools(t, f.forTurns(false, f.callerA), "any-turn-token"))
	if !slices.Equal(off, wantOff) {
		t.Errorf("turns' tools with the browser off = %v, want /mcp's and the conversations' %v", off, wantOff)
	}
	on := names(listTools(t, f.forTurns(true, f.callerA), "any-turn-token"))
	if slices.Contains(off, "write_computer_file") || slices.Contains(on, "write_computer_file") {
		t.Fatal("write_computer_file must only be offered where the server asks the owner, which is a computer's turn")
	}
	if slices.Contains(off, "routine_notify") || slices.Contains(on, "routine_notify") {
		t.Fatal("routine_notify must never be exposed through MCP")
	}
	wantOn := slices.Concat(wantOff, f.browserTools)
	slices.Sort(wantOn)
	if !slices.Equal(on, wantOn) {
		t.Errorf("turns' tools with the browser on = %v, want %v", on, wantOn)
	}
}

func TestToolsAreAnnotatedAsTheirDefinitionsSay(t *testing.T) {
	f := newFixture(t)
	for _, h := range []struct {
		name string
		h    http.Handler
		tok  string
	}{
		{"/mcp", f.endpoint, tokenA},
		{"turns", f.forTurns(true, f.callerA), "any-turn-token"},
	} {
		listed := listTools(t, h.h, h.tok)
		if len(listed) == 0 {
			t.Fatalf("%s lists nothing", h.name)
		}
		for _, tl := range listed {
			d := f.definitions[tl.Name]
			if tl.Annotations.ReadOnlyHint != d.ReadOnly {
				t.Errorf("%s: %s readOnlyHint = %v, tools.json says read_only %v", h.name, tl.Name, tl.Annotations.ReadOnlyHint, d.ReadOnly)
			}
			if tl.Annotations.OpenWorldHint == nil || *tl.Annotations.OpenWorldHint {
				t.Errorf("%s: %s openWorldHint = %v, want false", h.name, tl.Name, tl.Annotations.OpenWorldHint)
			}
		}
	}
	byName := map[string]listedTool{}
	for _, tl := range listTools(t, f.endpoint, tokenA) {
		byName[tl.Name] = tl
	}
	for _, name := range []string{"list_spaces", "read_doc", "list_cards", "list_apps", "list_integrations", "show_app", "list_app_rows", "query_app_rows", "app_catalog"} {
		if tl, ok := byName[name]; !ok || !tl.Annotations.ReadOnlyHint {
			t.Errorf("%s should be listed as read-only: %+v", name, tl)
		}
	}
	for _, name := range []string{"write_doc", "create_card", "update_card", "move_card", "comment_card", "set_blocked", "create_app", "update_app"} {
		if tl, ok := byName[name]; !ok || tl.Annotations.ReadOnlyHint {
			t.Errorf("%s changes things and must not be listed as read-only: %+v", name, tl)
		}
	}
}

func TestATokenOfOneWorkspaceCannotActInAnother(t *testing.T) {
	f := newFixture(t)

	for _, c := range []struct {
		token        string
		own, foreign int64
		name, other  string
	}{
		{tokenA, f.spaceA, f.spaceB, "alice", "bob"},
		{tokenB, f.spaceB, f.spaceA, "bob", "alice"},
	} {
		code, refused, text := callTool(t, f.endpoint, c.token, "list_spaces", nil)
		var listed struct {
			Spaces []struct {
				ID int64 `json:"id"`
			} `json:"spaces"`
		}
		if code != http.StatusOK || refused || json.Unmarshal([]byte(text), &listed) != nil {
			t.Fatalf("%s's list_spaces = %d %v %q", c.name, code, refused, text)
		}
		if len(listed.Spaces) != 1 || listed.Spaces[0].ID != c.own {
			t.Errorf("%s's token lists %+v, want only space %d", c.name, listed.Spaces, c.own)
		}
		for _, call := range []struct {
			tool string
			args map[string]any
		}{
			{"list_apps", map[string]any{"space_id": c.foreign}},
			{"list_integrations", map[string]any{"space_id": c.foreign}},
			{"list_boards", map[string]any{"space_id": c.foreign}},
			{"list_members", map[string]any{"space_id": c.foreign}},
			{"create_app", map[string]any{"space_id": c.foreign, "name": "x", "definition": map[string]any{}}},
		} {
			code, refused, text := callTool(t, f.endpoint, c.token, call.tool, call.args)
			if code != http.StatusOK || !refused || text != "error: not found" {
				t.Errorf("%s's token: %s in %s's space = %d %v %q, want the error not found", c.name, call.tool, c.other, code, refused, text)
			}
		}
		for _, tool := range []string{"list_apps", "list_integrations"} {
			if code, refused, text := callTool(t, f.endpoint, c.token, tool, map[string]any{"space_id": c.own}); code != http.StatusOK || refused {
				t.Errorf("%s's token: %s in their own space = %d %v %q", c.name, tool, code, refused, text)
			}
		}
	}
	var n int
	if err := f.db.QueryRow(`SELECT count(*) FROM apps`).Scan(&n); err != nil || n != 0 {
		t.Errorf("%d apps (%v), want none made across workspaces", n, err)
	}

	turns := f.forTurns(false, f.callerA)
	if code, refused, text := callTool(t, turns, "turn", "list_apps", map[string]any{"space_id": f.spaceB}); code != http.StatusOK || !refused || text != "error: not found" {
		t.Errorf("a turn of workspace one in workspace two's space = %d %v %q, want not found", code, refused, text)
	}
	if code, refused, text := callTool(t, turns, "turn", "list_apps", map[string]any{"space_id": f.spaceA}); code != http.StatusOK || refused {
		t.Errorf("a turn in its own space = %d %v %q", code, refused, text)
	}
}

func TestMCPRefusesWithoutAValidToken(t *testing.T) {
	f := newFixture(t)
	if _, err := f.db.Exec(`DELETE FROM memberships WHERE user_id = ?`, f.userB); err != nil {
		t.Fatal(err)
	}
	for name, token := range map[string]string{
		"none":                   "",
		"unknown":                auth.AccessTokenPrefix + "fake-token-nobody-has",
		"not a token":            "fake-bearer-without-prefix",
		"expired":                tokenExpired,
		"its user left the team": tokenB,
	} {
		rec := rpc(t, f.endpoint, token, "tools/list", map[string]any{})
		if rec.Code != http.StatusUnauthorized || rec.Header().Get("WWW-Authenticate") == "" {
			t.Errorf("%s: tools/list = %d %s (challenge %q), want 401 with a challenge", name, rec.Code, rec.Body, rec.Header().Get("WWW-Authenticate"))
		}
		if token != "" && strings.Contains(rec.Body.String(), strings.TrimPrefix(token, auth.AccessTokenPrefix)) {
			t.Errorf("%s: the reply echoes the token: %s", name, rec.Body)
		}
	}
	r := httptest.NewRequest(http.MethodPost, Path, strings.NewReader(`{}`))
	r.Header.Set("Cookie", "taskto_session=anything")
	r.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	f.endpoint.ServeHTTP(rec, r)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("a cookie = %d, want 401", rec.Code)
	}
}

func TestMCPRefusesCrossOriginRequests(t *testing.T) {
	f := newFixture(t)
	for name, h := range map[string]http.Handler{"/mcp": f.endpoint, "turns": f.forTurns(false, f.callerA)} {
		r := httptest.NewRequest(http.MethodPost, Path, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "Bearer "+tokenA)
		r.Header.Set("Sec-Fetch-Site", "cross-site")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s: a cross-site request = %d %s, want 403", name, rec.Code, rec.Body)
		}
	}
}

func TestForTurnsAnswersAuthorizeRefusals(t *testing.T) {
	f := newFixture(t)
	for _, c := range []struct {
		name      string
		err       error
		want      int
		challenge bool
	}{
		{"unauthorized", &agenttools.Refusal{Status: http.StatusUnauthorized, Message: "no valid turn"}, http.StatusUnauthorized, true},
		{"forbidden", &agenttools.Refusal{Status: http.StatusForbidden, Message: "tools are off"}, http.StatusForbidden, false},
		{"database", errors.New("disk on fire at /var/lib/secret"), http.StatusInternalServerError, false},
	} {
		h := f.forTurns(false, func(*http.Request) (agenttools.Caller, error) { return agenttools.Caller{}, c.err })
		rec := rpc(t, h, "turn", "tools/list", map[string]any{})
		if rec.Code != c.want || (rec.Header().Get("WWW-Authenticate") != "") != c.challenge {
			t.Errorf("%s: %d %s (challenge %q), want %d", c.name, rec.Code, rec.Body, rec.Header().Get("WWW-Authenticate"), c.want)
		}
		if strings.Contains(rec.Body.String(), "disk on fire") || strings.Contains(rec.Body.String(), "/var/lib") {
			t.Errorf("%s: the reply says what failed: %s", c.name, rec.Body)
		}
	}
}

const invoicing = `{
  "definition_version": 3,
  "components": [{"id":"root","component":"Text","text":"Invoices"}],
  "collection": {"fields": [
    {"name": "number", "type": "string", "required": true},
    {"name": "total", "type": "number", "required": true},
    {"name": "status", "type": "choice", "options": ["draft", "sent", "paid"]},
    {"name": "pay_url", "type": "string", "max_length": 2048},
    {"name": "payment_id", "type": "string", "max_length": 255}
  ]},
  "actions": {"send": {"kind": "update", "effects": [{
      "kind": "create_payment_link", "integration": "payments", "amount_field": "total", "currency": "EUR",
      "description": "Invoice {{number}}", "url_field": "pay_url", "id_field": "payment_id"}]}},
  "integrations": {"payments": {"kind": "payments", "on": {"payment.succeeded": {"set": {"status": {"value": "paid"}}}}}}
}`

func TestATokenListsOnlySafeFieldsOfItsSpacesIntegrations(t *testing.T) {
	f := newFixture(t)
	integration := func(ws, space int64, name string) {
		t.Helper()
		var id int64
		if err := f.db.QueryRow(`INSERT INTO integrations (workspace_id, public_id, provider, name, display_name, mode, settings,
				max_amount_minor, currencies)
			VALUES (?, ?, 'stripe', ?, ?, 'test', '{"location_id":"canary-location"}', 123456, '["EUR","USD"]') RETURNING id`,
			ws, (name + "c4c4c4c4c4c4c4c4c4c4c4c4c4c4c4c4")[:32], name, strings.ToUpper(name[:1])+name[1:]).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if _, err := f.db.Exec(`INSERT INTO integration_secrets (integration_id, name, sealed) VALUES (?, 'api_key', x'6e6f742d612d726561322d6b6579')`, id); err != nil {
			t.Fatal(err)
		}
		if _, err := f.db.Exec(`INSERT INTO integration_spaces (integration_id, space_id) VALUES (?, ?)`, id, space); err != nil {
			t.Fatal(err)
		}
	}
	integration(f.wsA, f.spaceA, "shop")
	integration(f.wsB, f.spaceB, "elsewhere")

	var def map[string]any
	if err := json.Unmarshal([]byte(invoicing), &def); err != nil {
		t.Fatal(err)
	}
	made := func(token string, space int64) int64 {
		t.Helper()
		code, refused, text := callTool(t, f.endpoint, token, "create_app", map[string]any{"space_id": space, "name": "Invoices", "definition": def})
		var app struct {
			ID int64 `json:"id"`
		}
		if code != http.StatusOK || refused || json.Unmarshal([]byte(text), &app) != nil || app.ID == 0 {
			t.Fatalf("create_app = %d %v %q", code, refused, text)
		}
		return app.ID
	}
	appA, appB := made(tokenA, f.spaceA), made(tokenB, f.spaceB)

	code, refused, text := callTool(t, f.endpoint, tokenA, "list_integrations", map[string]any{"space_id": f.spaceA})
	if code != http.StatusOK || refused {
		t.Fatalf("list_integrations = %d %v %q", code, refused, text)
	}
	var out struct {
		Integrations []map[string]any `json:"integrations"`
		Slots        []map[string]any `json:"slots"`
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Integrations) != 1 || len(out.Integrations[0]) != 4 || out.Integrations[0]["name"] != "shop" ||
		out.Integrations[0]["kind"] != "payments" || out.Integrations[0]["status"] != "active" || out.Slots == nil || len(out.Slots) != 0 {
		t.Fatalf("the reply = %s", text)
	}
	for _, leak := range []string{"stripe", "c4c4c4", "canary", "123456", "EUR", "api_key", "secret", "elsewhere", `"id"`} {
		if strings.Contains(text, leak) {
			t.Errorf("the reply holds %q: %s", leak, text)
		}
	}

	code, refused, text = callTool(t, f.endpoint, tokenA, "list_integrations", map[string]any{"space_id": f.spaceA, "app_id": appA})
	if code != http.StatusOK || refused || json.Unmarshal([]byte(text), &out) != nil || len(out.Slots) != 1 ||
		out.Slots[0]["slot"] != "payments" || out.Slots[0]["status"] != "none" || len(out.Slots[0]) != 5 {
		t.Fatalf("the slots = %d %v %s", code, refused, text)
	}
	for _, leak := range []string{"contract", "hash", "pay_url", "total", "canary"} {
		if strings.Contains(text, leak) {
			t.Errorf("the slots hold %q: %s", leak, text)
		}
	}

	for _, c := range []struct {
		why   string
		token string
		args  map[string]any
	}{
		{"another workspace's space", tokenA, map[string]any{"space_id": f.spaceB}},
		{"another workspace's app, in its space", tokenA, map[string]any{"space_id": f.spaceB, "app_id": appB}},
		{"another workspace's app, in her own space", tokenA, map[string]any{"space_id": f.spaceA, "app_id": appB}},
		{"her app, from the other workspace", tokenB, map[string]any{"space_id": f.spaceA, "app_id": appA}},
		{"her app, in the other's space", tokenB, map[string]any{"space_id": f.spaceB, "app_id": appA}},
	} {
		if code, refused, text := callTool(t, f.endpoint, c.token, "list_integrations", c.args); code != http.StatusOK || !refused || text != "error: not found" {
			t.Errorf("%s: %d %v %q, want not found", c.why, code, refused, text)
		}
	}
}

func TestAnAccessTokenGivesAnAppAnIconOnlyInItsOwnWorkspace(t *testing.T) {
	f := newFixture(t)
	var listed struct {
		Result struct {
			Tools []struct {
				Name        string `json:"name"`
				InputSchema struct {
					Properties map[string]struct {
						Type string `json:"type"`
					} `json:"properties"`
				} `json:"inputSchema"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rpc(t, f.endpoint, tokenA, "tools/list", map[string]any{}).Body.Bytes(), &listed); err != nil {
		t.Fatal(err)
	}
	offered := 0
	for _, tl := range listed.Result.Tools {
		if (tl.Name == "create_app" || tl.Name == "update_app") && tl.InputSchema.Properties["icon"].Type == "string" {
			offered++
		}
	}
	if offered != 2 {
		t.Fatalf("%d of create_app and update_app offer an icon", offered)
	}

	var def map[string]any
	if err := json.Unmarshal([]byte(invoicing), &def); err != nil {
		t.Fatal(err)
	}
	code, refused, text := callTool(t, f.endpoint, tokenA, "create_app", map[string]any{"space_id": f.spaceA, "name": "Iconic", "icon": "🧾", "definition": def})
	var app struct {
		ID   int64  `json:"id"`
		Icon string `json:"icon"`
	}
	if code != http.StatusOK || refused || json.Unmarshal([]byte(text), &app) != nil || app.ID == 0 || app.Icon != "🧾" {
		t.Fatalf("create_app with an icon = %d %v %q", code, refused, text)
	}
	if code, refused, text := callTool(t, f.endpoint, tokenA, "create_app", map[string]any{"space_id": f.spaceA, "name": "Bad", "icon": "abc", "definition": def}); code != http.StatusOK || !refused {
		t.Fatalf("create_app with a bad icon = %d %v %q", code, refused, text)
	}
	update := func(token string, args map[string]any) (bool, string) {
		_, refused, text := callTool(t, f.endpoint, token, "update_app", args)
		return refused, text
	}
	if refused, text := update(tokenA, map[string]any{"space_id": f.spaceA, "app_id": app.ID, "version": 1, "icon": "🇧🇷"}); refused || !strings.Contains(text, "🇧🇷") {
		t.Fatalf("update_app with an icon = %v %q", refused, text)
	}
	if refused, _ := update(tokenA, map[string]any{"space_id": f.spaceA, "app_id": app.ID, "version": 1, "icon": "🏠"}); !refused {
		t.Fatal("a stale version changed the icon")
	}
	if refused, _ := update(tokenA, map[string]any{"space_id": f.spaceA, "app_id": app.ID, "version": 2, "icon": "abc"}); !refused {
		t.Fatal("a bad icon was accepted")
	}
	if refused, text := update(tokenB, map[string]any{"space_id": f.spaceA, "app_id": app.ID, "version": 2, "icon": "🏠"}); !refused || text != "error: not found" {
		t.Fatalf("another workspace's token changed the icon: %v %q", refused, text)
	}
	if _, _, text := callTool(t, f.endpoint, tokenA, "show_app", map[string]any{"space_id": f.spaceA, "app_id": app.ID}); !strings.Contains(text, "🇧🇷") {
		t.Fatalf("show_app = %q", text)
	}
}

func TestAppCatalogRefusesAnExplicitInvalidTopicOnBothEndpoints(t *testing.T) {
	f := newFixture(t)
	endpoints := map[string]func() (http.Handler, string){
		"mcp":     func() (http.Handler, string) { return f.endpoint, tokenA },
		"cli-mcp": func() (http.Handler, string) { return f.forTurns(false, f.callerA), "any-turn-token" },
	}
	for name, endpoint := range endpoints {
		h, token := endpoint()
		code, refused, text := callTool(t, h, token, "app_catalog", map[string]any{})
		if code != http.StatusOK || refused || !strings.Contains(text, `"topics"`) {
			t.Fatalf("%s: app_catalog without a topic = %d %v %.80q", name, code, refused, text)
		}
		code, refused, text = callTool(t, h, token, "app_catalog", map[string]any{"topic": "series"})
		if code != http.StatusOK || refused || !strings.Contains(text, `"topic":"series"`) {
			t.Fatalf("%s: app_catalog series = %d %v %.80q", name, code, refused, text)
		}
		for _, topic := range []any{"", nil, "nothing", 3} {
			code, refused, text := callTool(t, h, token, "app_catalog", map[string]any{"topic": topic})
			if code != http.StatusOK || !refused || !strings.Contains(text, "topic must be one of") {
				t.Errorf("%s: app_catalog topic %#v = %d %v %.80q", name, topic, code, refused, text)
			}
		}
	}
}

type notReadyBrowser struct{}

func (notReadyBrowser) Call(context.Context, int64, int64, int64, string, json.RawMessage) (any, error) {
	return nil, &agenttools.Refusal{Status: http.StatusServiceUnavailable, Code: apierr.CodeCLIWorkerNotReady, Message: "the CLI worker isn't ready yet: try again in a moment"}
}

func TestForTurnsKeepsARefusalsCode(t *testing.T) {
	f := newFixture(t)
	if _, err := f.db.Exec(`INSERT INTO conversations (id, workspace_id, owner_id, agent_id, title) VALUES (1, ?, ?, 901, '')`, f.wsA, f.userA); err != nil {
		t.Fatal(err)
	}
	tools := agenttools.New(agenttools.Options{DB: f.db, Browser: notReadyBrowser{}, Policy: agentpolicy.New(f.db)})
	h := ForTurns("test", f.callerA, tools, true)
	_, isError, text := callTool(t, h, "any-turn-token", "browser_tabs", map[string]any{})
	if !isError || !strings.Contains(text, string(apierr.CodeCLIWorkerNotReady)) {
		t.Errorf("browser_tabs = %v %q, want an error with the code %s", isError, text, apierr.CodeCLIWorkerNotReady)
	}
}

func TestForTurnsKeepsATokenRefusalsCode(t *testing.T) {
	f := newFixture(t)
	h := f.forTurns(false, func(*http.Request) (agenttools.Caller, error) {
		return agenttools.Caller{}, &agenttools.Refusal{Status: http.StatusServiceUnavailable, Code: apierr.CodeCLIWorkerNotReady, Message: "not ready"}
	})
	rec := rpc(t, h, "any-turn-token", "tools/list", map[string]any{})
	var body struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if rec.Code != http.StatusServiceUnavailable || body.Code != string(apierr.CodeCLIWorkerNotReady) {
		t.Errorf("a refused token = %d %s, want 503 with %s", rec.Code, rec.Body, apierr.CodeCLIWorkerNotReady)
	}
}

func TestScopedTurnConnectors(t *testing.T) {
	f := newFixture(t)
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := f.db.ExecContext(t.Context(), q, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec("INSERT INTO conversations(id,agent_id,owner_id,workspace_id) VALUES(1,11,?,?)", f.userA, f.wsA)
	exec("INSERT INTO memberships(workspace_id,user_id,role) VALUES(?,?,'member')", f.wsA, f.userB)
	exec("INSERT INTO conversations(id,agent_id,owner_id,workspace_id) VALUES(2,12,?,?)", f.userB, f.wsA)
	exec("INSERT INTO workspace_keys(id,workspace_id,name,endpoint,tool,header,source,sealed) VALUES(1,?,'SYNC','https://example.org/mcp','sync','bearer','local',x'00')", f.wsA)
	exec("INSERT INTO workspace_key_users VALUES(?,1,?)", f.wsA, f.userA)
	const action = "team_1_SYNC"
	h := f.forTurns(false, func(r *http.Request) (agenttools.Caller, error) {
		if r.Header.Get("Authorization") == "Bearer other" {
			return agenttools.Caller{User: f.userB, Workspace: f.wsA, Conversation: 2}, nil
		}
		return f.callerA(r)
	})
	has := func(h http.Handler, token string) bool {
		return slices.Contains(names(listTools(t, h, token)), action)
	}
	if !has(h, "owner") || has(h, "other") || has(f.endpoint, tokenA) {
		t.Fatal("wrong connector list")
	}
	advertised := false
	for _, tool := range listTools(t, h, "owner") {
		class, _ := tool.Meta[ClassMetaKey].(string)
		if _, valid := agenttools.ClassOf(agenttools.SurfaceAgent, tool.Name); !valid || !agenttools.Class(class).Valid() {
			t.Errorf("%s is advertised with the class %q", tool.Name, class)
		}
		if tool.Name == action {
			advertised = true
			if class != string(agenttools.ClassExternal) {
				t.Errorf("the connector action %s is advertised as %q, want external", action, class)
			}
		}
	}
	if !advertised {
		t.Fatal("the connector action is not advertised")
	}
	_, failed, msg := callTool(t, h, "owner", action, map[string]any{})
	if !failed || msg != "action failed or access ended" {
		t.Fatal("broken seal did not fail closed")
	}
	routine := f.forTurns(true, func(*http.Request) (agenttools.Caller, error) {
		return agenttools.Caller{User: f.userA, Workspace: f.wsA, Conversation: 1, CLITurn: true, Unattended: true}, nil
	})
	offered := names(listTools(t, routine, "owner"))
	if !slices.Contains(offered, "write_doc") || !slices.Contains(offered, "move_card") {
		t.Fatalf("a routine's turn is offered %v", offered)
	}
	for _, name := range offered {
		if strings.HasPrefix(name, "browser_") || strings.HasPrefix(name, agenttools.ConnectorPrefix) {
			t.Errorf("a routine's turn is offered %s", name)
		}
	}
	exec("DELETE FROM workspace_key_users")
	if has(h, "owner") {
		t.Fatal("revoked connector still visible")
	}
	if _, failed, _ := callTool(t, h, "owner", action, map[string]any{}); !failed {
		t.Fatal("revoked tool callable")
	}
}

type turnSources struct{ calls int }

func (p *turnSources) FileSources(context.Context, int64, int64) ([]integrations.FileSource, error) {
	p.calls++
	return []integrations.FileSource{{ID: 7}}, nil
}

func (p *turnSources) SearchFiles(context.Context, int64, int64, int64, string, string) (integrations.FileList, error) {
	p.calls++
	return integrations.FileList{Items: []integrations.FileItem{{ID: "abc", Name: "Report"}}}, nil
}

func (p *turnSources) ReadFile(context.Context, int64, int64, int64, string) (string, error) {
	p.calls++
	return "quarterly forecast", nil
}

type turnBrowser struct {
	calls int
	huge  bool
}

func (b *turnBrowser) Call(context.Context, int64, int64, int64, string, json.RawMessage) (any, error) {
	b.calls++
	if b.huge {
		return map[string]any{"tabs": strings.Repeat("title ", 20<<10)}, nil
	}
	return map[string]any{"tab": map[string]any{"title": "Inbox", "url": "https://mail.example.com"}}, nil
}

func (f *fixture) turnConversation(t *testing.T, id int64) {
	t.Helper()
	if _, err := f.db.Exec(`INSERT INTO conversations (id, workspace_id, owner_id, agent_id, title) VALUES (?, ?, ?, ?, '')`, id, f.wsA, f.userA, 900+id); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) marked(t *testing.T, id int64) bool {
	t.Helper()
	var held bool
	if err := f.db.QueryRow(`SELECT owner_only_content = 1 FROM conversations WHERE id = ?`, id).Scan(&held); err != nil {
		t.Fatal(err)
	}
	return held
}

func (f *fixture) readerOf(t *testing.T, id int64) {
	t.Helper()
	if _, err := f.db.Exec(`INSERT INTO conversation_members (conversation_id, user_id, role, added_by) VALUES (?, ?, 'viewer', ?)`, id, f.userB, f.userA); err != nil {
		t.Fatal(err)
	}
}

func TestOwnerOnlyReadsThroughTheTurnsRouteMarkOrRefuseLikeTheSidecarsRoute(t *testing.T) {
	calls := map[string]map[string]any{
		"read_file":        {"ref": "drive:7:abc"},
		"search_files":     {"integration": 7, "query": "plan"},
		"browser_tabs":     {},
		"browser_open":     {"url": "https://example.com"},
		"browser_navigate": {"tab": "T1", "url": "https://example.com"},
		"browser_snapshot": {"tab": "T1"},
		"browser_click":    {"tab": "T1", "ref": "e1"},
		"browser_type":     {"tab": "T1", "ref": "e1", "text": "hi"},
		"browser_press":    {"tab": "T1", "key": "Enter"},
		"browser_help":     {"tab": "T1", "reason": "login", "message": "sign in"},
	}
	for name, args := range calls {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.turnConversation(t, 1)
			sources, browser := &turnSources{}, &turnBrowser{}
			tools := agenttools.New(agenttools.Options{DB: f.db, FileService: sources, Browser: browser, Policy: agentpolicy.New(f.db)})
			h := ForTurns("test", f.callerA, tools, true)

			if _, refused, text := callTool(t, h, "any-turn-token", name, args); refused {
				t.Fatalf("%s by the conversation's owner = %q", name, text)
			}
			if !f.marked(t, 1) {
				t.Fatal("the conversation isn't marked")
			}

			f.turnConversation(t, 2)
			f.readerOf(t, 2)
			shared := ForTurns("test", func(*http.Request) (agenttools.Caller, error) {
				return agenttools.Caller{Workspace: f.wsA, User: f.userA, Conversation: 2}, nil
			}, tools, true)
			before := sources.calls + browser.calls
			_, refused, text := callTool(t, shared, "any-turn-token", name, args)
			if !refused || !strings.Contains(text, "conversation_file_sources_private") && !strings.Contains(text, "conversation_browser_private") {
				t.Fatalf("%s in a conversation a reader has = %v %q, want a refusal with the privacy code", name, refused, text)
			}
			if sources.calls+browser.calls != before || f.marked(t, 2) {
				t.Fatalf("%s reached its source or marked a conversation a reader has", name)
			}
		})
	}
}

func TestAnOversizeResultThroughTheTurnsRouteLeavesNoMark(t *testing.T) {
	f := newFixture(t)
	f.turnConversation(t, 1)
	tools := agenttools.New(agenttools.Options{DB: f.db, Browser: &turnBrowser{huge: true}, Policy: agentpolicy.New(f.db)})
	h := ForTurns("test", f.callerA, tools, true)
	if _, refused, text := callTool(t, h, "any-turn-token", "browser_tabs", map[string]any{}); !refused || !strings.Contains(text, "over 64 KiB") {
		t.Fatalf("an oversize tab list = %v %.120q, want a refusal that says it is too big", refused, text)
	}
	if f.marked(t, 1) {
		t.Fatal("a result that was refused marked the conversation")
	}
}
