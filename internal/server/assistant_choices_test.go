package server

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/serverkey"
)

const (
	choiceIssuer   = "https://workspace.example"
	choiceCallback = "http://127.0.0.1:49152/callback"
)

var choiceTools = map[string][]string{
	"write_docs": {"delete_doc", "move_doc", "restore_doc", "write_doc"},
	"boards": {"archive_card", "comment_card", "create_board", "create_card", "list_boards", "list_cards", "list_members", "move_card",
		"restore_card", "search_cards", "set_blocked", "show_card", "update_board", "update_card"},
	"apps": {"app_catalog", "create_app", "duplicate_app", "install_app_template", "install_gallery_app", "list_app_actions",
		"list_app_effects", "list_app_releases", "list_app_rows", "list_app_templates", "list_apps", "list_gallery_apps",
		"list_integrations", "publish_app", "query_app_rows", "run_app_action", "search_records", "show_app", "show_app_roles", "update_app"},
}

type connection struct {
	s        *stack
	client   string
	verifier string
}

func newConnection(t *testing.T) *connection {
	t.Helper()
	key, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := newStackWith(t, func(o *Options) { o.Auth.Key = key; o.Auth.PublicURL = choiceIssuer })
	reg := s.request("POST", "/oauth/register", map[string]any{"client_name": "Studio", "redirect_uris": []string{choiceCallback}, "token_endpoint_auth_method": "none"})
	return &connection{s: s, client: decode(reg)["client_id"].(string), verifier: strings.Repeat("a", 50)}
}

func (c *connection) consent(p person, grant map[string]any, extra url.Values) (int, map[string]any) {
	c.s.t.Helper()
	sum := sha256.Sum256([]byte(c.verifier))
	query := url.Values{"client_id": {c.client}, "redirect_uri": {choiceCallback}, "resource": {choiceIssuer + "/mcp"}, "response_type": {"code"},
		"code_challenge_method": {"S256"}, "code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}}
	maps.Copy(query, extra)
	return c.s.browser(p.cookie, http.MethodPost, fmt.Sprintf("/api/workspaces/%d/assistant-consent", c.s.one),
		map[string]any{"query": query.Encode(), "allow": true, "assistant": grant})
}

func (c *connection) exchange(form url.Values) (int, map[string]any) {
	c.s.t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(form.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	c.s.h.ServeHTTP(rec, r)
	return rec.Code, decode(rec)
}

func (c *connection) approve(p person, choices []string, extra, form url.Values) string {
	c.s.t.Helper()
	grant := map[string]any{"open": "blocked"}
	for _, choice := range choices {
		grant[choice] = true
	}
	code, out := c.consent(p, grant, extra)
	if code != http.StatusOK {
		c.s.t.Fatalf("approval of %v = %d %v", choices, code, out)
	}
	back, err := url.Parse(out["redirect"].(string))
	if err != nil {
		c.s.t.Fatal(err)
	}
	send := url.Values{"client_id": {c.client}, "code": {back.Query().Get("code")}, "code_verifier": {c.verifier}, "redirect_uri": {choiceCallback},
		"resource": {choiceIssuer + "/mcp"}, "grant_type": {"authorization_code"}}
	maps.Copy(send, form)
	code, reply := c.exchange(send)
	if code != http.StatusOK || reply["refresh_token"] != nil {
		c.s.t.Fatalf("exchange = %d %v", code, reply)
	}
	return reply["access_token"].(string)
}

func (s *stack) toolNames(token string) []string {
	s.t.Helper()
	var reply struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(s.listedTools(token)), &reply); err != nil {
		s.t.Fatal(err)
	}
	names := []string{}
	for _, tool := range reply.Result.Tools {
		names = append(names, tool.Name)
	}
	slices.Sort(names)
	return names
}

func (s *stack) wantRefused(token, name string, args map[string]any, saying string) {
	s.t.Helper()
	if _, refused, text := s.tool(token, name, args); !refused || !strings.Contains(text, saying) {
		s.t.Fatalf("%s = refused %v %s, want a refusal saying %q", name, refused, text, saying)
	}
}

func (s *stack) wantOutOfScope(raw, name string) {
	s.t.Helper()
	msg := fmt.Sprintf(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":%q,"arguments":{}}}`, name)
	r := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(msg))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	bearer(raw)(r)
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, r)
	if !strings.Contains(rec.Body.String(), "unknown tool") {
		s.t.Errorf("/mcp answers a call of %s with %d %s", name, rec.Code, rec.Body)
	}
	accounts := auth.New(s.db, auth.Options{})
	user, token, err := accounts.LookupToken(s.t.Context(), raw)
	if err != nil {
		s.t.Fatal(err)
	}
	client := &agenttools.Assistant{AssistantClient: auth.AssistantClient{Accounts: accounts, User: user.ID, Token: token}}
	_, err = s.tools.Call(s.t.Context(), agenttools.Caller{Workspace: token.WorkspaceID, User: user.ID, Token: token.Name, Assistant: client}, name, json.RawMessage(`{}`))
	if err == nil || err.Error() != "assistant scope refused" {
		s.t.Errorf("the dispatch answers a call of %s with %v", name, err)
	}
}

func TestAConnectionMayDoOnlyWhatItsApprovalChose(t *testing.T) {
	c := newConnection(t)
	every := []string{}
	for _, tools := range choiceTools {
		every = append(every, tools...)
	}
	for name, choices := range map[string][]string{"nothing": {}, "documents": {"write_docs"}, "boards": {"boards"}, "apps": {"apps"},
		"two": {"write_docs", "apps"}, "all": {"write_docs", "boards", "apps"}} {
		raw := c.approve(c.s.alice, choices, nil, nil)
		want := []string{"list_spaces"}
		for _, choice := range choices {
			want = append(want, choiceTools[choice]...)
		}
		slices.Sort(want)
		if got := c.s.toolNames(raw); !slices.Equal(got, want) {
			t.Errorf("%s: tools/list = %v, want %v", name, got, want)
		}
		for _, tool := range append([]string{"open_in_app", "update_my_settings", "create_record", "list_records", "search_files", "open_conversation", "read_doc"}, every...) {
			if slices.Contains(want, tool) {
				continue
			}
			c.s.wantOutOfScope(raw, tool)
		}
	}
	if n := c.s.scalar(`SELECT count(*) FROM access_tokens WHERE json_type(assistant, '$.write_docs') IS NOT NULL`); n != 3 {
		t.Errorf("%d connections store the documents choice, want the 3 that chose it", n)
	}
}

func TestAChoiceNeverPassesItsOwnersAccess(t *testing.T) {
	c := newConnection(t)
	s := c.s
	raw := c.approve(s.alice, []string{"write_docs", "boards", "apps"}, nil, nil)
	doc := func(space int64) map[string]any {
		return map[string]any{"space_id": space, "path": "plan.md", "content": "# Plan\n"}
	}
	s.toolOK(raw, "write_doc", doc(s.alice.private))
	card := s.toolOK(raw, "create_card", map[string]any{"space_id": s.alice.private, "board_id": s.alicePersonalBoard, "title": "From the agent"})
	if card["id"] == nil && card["card"] == nil {
		t.Fatalf("create_card = %v", card)
	}
	for name, space := range map[string]int64{"another person's private space": s.bob.private, "a space the owner isn't in": s.secret, "the owner's space of another workspace": s.alicePrivate2} {
		t.Run(name, func(t *testing.T) {
			s.wantRefused(raw, "write_doc", doc(space), "not found")
			s.wantRefused(raw, "list_boards", map[string]any{"space_id": space}, "not found")
			s.wantRefused(raw, "list_apps", map[string]any{"space_id": space}, "not found")
		})
	}
	s.exec(`UPDATE space_members SET role = 'viewer' WHERE space_id = ? AND user_id = ?`, s.team, s.bob.id)
	reader := c.approve(s.bob, []string{"write_docs"}, nil, nil)
	if _, refused, text := s.tool(reader, "write_doc", doc(s.team)); !refused {
		t.Fatalf("a viewer's connection wrote: %s", text)
	}
}

func TestTheAgentPolicyStillLimitsAChoice(t *testing.T) {
	c := newConnection(t)
	s := c.s
	raw := c.approve(s.alice, []string{"write_docs", "boards"}, nil, nil)
	version := 0
	policy := func(mod func(map[string]any)) {
		t.Helper()
		if code, reply := s.browser(s.alice.cookie, http.MethodPut, s.agentPolicyPath(s.one), agentPolicyBody(version, mod)); code != http.StatusOK {
			t.Fatalf("policy = %d %v", code, reply)
		}
		version++
	}
	doc := map[string]any{"space_id": s.team, "path": "plan.md", "content": "# Plan\n"}
	policy(func(b map[string]any) { b["denied_classes"] = []string{"write"} })
	if got := s.toolNames(raw); slices.Contains(got, "write_doc") || !slices.Contains(got, "delete_doc") || !slices.Contains(got, "list_boards") {
		t.Fatalf("with write denied tools/list = %v", got)
	}
	s.wantRefused(raw, "write_doc", doc, "agent_tool_denied")
	policy(func(b map[string]any) { b["approval_classes"] = []string{"write"} })
	s.wantRefused(raw, "write_doc", doc, "agent_approval_unavailable")
	policy(func(b map[string]any) { b["denied_spaces"] = []map[string]int64{s.spaceRef(s.team)} })
	s.wantRefused(raw, "write_doc", doc, "agent_space_denied")
	s.wantRefused(raw, "list_boards", map[string]any{"space_id": s.team}, "agent_space_denied")
	policy(nil)
	s.toolOK(raw, "write_doc", doc)
}

func TestAClientCannotAskForMoreThanWasApproved(t *testing.T) {
	c := newConnection(t)
	for _, scope := range []string{"mcp boards", "boards", "write_docs", "mcp apps"} {
		if code, out := c.consent(c.s.alice, map[string]any{"open": "blocked"}, url.Values{"scope": {scope}}); code != http.StatusBadRequest {
			t.Fatalf("scope %q = %d %v", scope, code, out)
		}
	}
	asking := url.Values{"write_docs": {"true"}, "boards": {"true"}, "apps": {"true"}, "assistant": {`{"boards":true}`}}
	raw := c.approve(c.s.alice, []string{"write_docs"}, asking, asking)
	want := append([]string{"list_spaces"}, choiceTools["write_docs"]...)
	slices.Sort(want)
	if got := c.s.toolNames(raw); !slices.Equal(got, want) {
		t.Fatalf("a client that asked for more lists %v, want %v", got, want)
	}
	before := c.s.scalar(`SELECT count(*) FROM access_tokens`)
	for _, token := range []string{raw, "anything"} {
		form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {token}, "client_id": {c.client}, "resource": {choiceIssuer + "/mcp"},
			"code_verifier": {c.verifier}, "redirect_uri": {choiceCallback}, "scope": {"mcp boards"}}
		if code, reply := c.exchange(form); code != http.StatusBadRequest || reply["access_token"] != nil {
			t.Fatalf("a refresh = %d %v", code, reply)
		}
	}
	if got := c.s.scalar(`SELECT count(*) FROM access_tokens`); got != before {
		t.Fatalf("a refused refresh left %d tokens, want %d", got, before)
	}
}

func TestAConnectionFromBeforeTheChoicesGainsNothing(t *testing.T) {
	s := newStack(t)
	raw := auth.AccessTokenPrefix + "fake-token-from-before-the-choices"
	sum := sha256.Sum256([]byte(raw))
	s.exec(`INSERT INTO access_tokens (user_id, workspace_id, name, token_hash, file_tools, assistant) VALUES (?, ?, 'old', ?, 0, ?)`,
		s.alice.id, s.one, hex.EncodeToString(sum[:]), `{"host":"client.example","open":"blocked","change":false,"files":true,"routines":false,"shared":false}`)
	want := []string{"doc_history", "list_docs", "list_spaces", "read_doc", "search_docs"}
	if got := s.toolNames(raw); !slices.Equal(got, want) {
		t.Fatalf("an existing connection lists %v, want %v", got, want)
	}
	for _, tools := range choiceTools {
		for _, tool := range tools {
			s.wantOutOfScope(raw, tool)
		}
	}
}

func TestOnlyTheOwnersBrowserChangesAChoiceAndEachIsAudited(t *testing.T) {
	c := newConnection(t)
	s := c.s
	raw := c.approve(s.alice, []string{"boards"}, nil, nil)
	event := func(action string) map[string]any {
		t.Helper()
		rows, err := audit.List(t.Context(), s.db, audit.Filter{Action: action, Workspace: s.one})
		if err != nil || len(rows) != 1 {
			t.Fatalf("%s: %d events, %v", action, len(rows), err)
		}
		return rows[0].Details
	}
	created := event(audit.AccessTokenCreated)
	if created["write_docs"] != false || created["boards"] != true || created["apps"] != false {
		t.Fatalf("the approval is audited as %v", created)
	}
	for name, value := range created {
		if text, ok := value.(string); ok && !slices.Contains([]string{"blocked", "off"}, text) {
			t.Errorf("the approval's event holds %s = %q", name, text)
		}
	}
	base := fmt.Sprintf("/api/workspaces/%d/tokens", s.one)
	_, list := s.browser(s.alice.cookie, http.MethodGet, base, nil)
	token := list["tokens"].([]any)[0].(map[string]any)
	if grant := token["assistant"].(map[string]any); grant["boards"] != true || grant["write_docs"] != nil || grant["apps"] != nil {
		t.Fatalf("the list shows %v", grant)
	}
	path := fmt.Sprintf("%s/%d", base, id(token["id"]))
	patch := map[string]any{"read_conversations": false, "scope_revision": token["scope_revision"], "assistant": map[string]any{"open": "blocked", "apps": true}, "password": fakePassword}
	if code, _ := s.browser(s.bob.cookie, http.MethodPatch, path, patch); code != http.StatusNotFound {
		t.Fatalf("another member's change = %d", code)
	}
	if code, _ := s.api(raw, http.MethodPatch, path, patch); code != http.StatusForbidden {
		t.Fatalf("the connection's own change = %d", code)
	}
	if n := s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'access_token_scope_changed'`); n != 0 {
		t.Fatalf("%d refused changes were recorded", n)
	}
	if !slices.Contains(s.toolNames(raw), "list_boards") {
		t.Fatal("a refused change took the choice away")
	}
	if code, _ := s.browser(s.alice.cookie, http.MethodPatch, path, patch); code != http.StatusNoContent {
		t.Fatalf("the owner's change = %d", code)
	}
	if changed := event(audit.AccessTokenScopeChanged); changed["boards"] != false || changed["apps"] != true {
		t.Fatalf("the change is audited as %v", changed)
	}
	if got := s.toolNames(raw); slices.Contains(got, "list_boards") || !slices.Contains(got, "list_apps") {
		t.Fatalf("after the change tools/list = %v", got)
	}
}

func TestAConnectionRevokedDuringAWriteWritesNothing(t *testing.T) {
	c := newConnection(t)
	s := c.s
	raw := c.approve(s.alice, []string{"write_docs"}, nil, nil)
	s.hooks.BeforeQuery("SELECT name, email FROM users WHERE id", func() { s.exec(`DELETE FROM access_tokens`) })
	s.wantRefused(raw, "write_doc", map[string]any{"space_id": s.alice.private, "path": "late.md", "content": "x"}, "assistant access changed")
	if code, body := s.browser(s.alice.cookie, http.MethodGet, s.docs(s.one, s.alice.private)+"/late.md", nil); code != http.StatusNotFound {
		t.Fatalf("a revoked connection wrote the document: %d %v", code, body)
	}
}
