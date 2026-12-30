package server

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/apitypes/nonnull"
	"taskto.ai/taskto/internal/audit/audittest"
	"taskto.ai/taskto/internal/serverkey"
	"taskto.ai/taskto/internal/vault"
)

func personalKeys(t *testing.T) (*stack, *serverkey.Key, string) {
	t.Helper()
	key, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	s := newStackWith(t, func(o *Options) { o.Auth.Key = key })
	return s, key, fmt.Sprintf("/api/me/workspaces/%d/keys", s.one)
}

func TestPersonalKeyIsolation(t *testing.T) {
	s, _, path := personalKeys(t)
	body := map[string]any{"name": "WORK", "value": "synthetic-value-for-isolation"}
	list := func(cookie, path string) []vault.Entry {
		t.Helper()
		rec := s.request(http.MethodGet, path, nil, sameOrigin(cookie))
		var reply vault.List
		if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" || json.Unmarshal(rec.Body.Bytes(), &reply) != nil {
			t.Fatalf("list returned %d", rec.Code)
		}
		nonnull.Require(t, reply)
		return reply.Keys
	}
	s.refused("", http.MethodPost, path, body, http.StatusUnauthorized, "not_logged_in")
	other := fmt.Sprintf("/api/me/workspaces/%d/keys", s.two)
	s.refused(s.bob.cookie, http.MethodPost, other, body, http.StatusNotFound, "workspace_not_found")
	s.refused(s.bob.cookie, http.MethodGet, other, nil, http.StatusNotFound, "workspace_not_found")
	s.refused(s.bob.cookie, http.MethodPost, path, map[string]any{"name": "WORK", "value": "test", "user_id": s.alice.id}, http.StatusBadRequest, "invalid_json")
	if code, _ := s.browser(s.bob.cookie, http.MethodPost, path, body); code != http.StatusCreated {
		t.Fatalf("create returned %d", code)
	}
	entries := list(s.bob.cookie, path)
	if len(entries) != 1 || entries[0].Name != "WORK" {
		t.Fatal("missing owner entry")
	}
	one := fmt.Sprintf("%s/%d", path, entries[0].ID)
	token, _ := s.newToken(s.bob.cookie, s.one, "browser required")
	for _, q := range []struct {
		method, path string
		body         any
	}{{http.MethodGet, path, nil}, {http.MethodPost, path, body}, {http.MethodDelete, one, nil}} {
		if code, reply := s.api(token, q.method, q.path, q.body); code != http.StatusForbidden || reply["code"] != "token_refused" {
			t.Fatalf("token %s returned %d", q.method, code)
		}
	}
	if len(list(s.alice.cookie, path)) != 0 {
		t.Fatal("admin sees another user's keys")
	}
	if code, _ := s.browser(s.alice.cookie, http.MethodDelete, one, nil); code != http.StatusNoContent {
		t.Fatalf("delete returned %d", code)
	}
	if len(list(s.bob.cookie, path)) != 1 {
		t.Fatal("admin removed another user's key")
	}
	if code, _ := s.browser(s.alice.cookie, http.MethodPost, path, body); code != http.StatusCreated {
		t.Fatal("names must be scoped by owner")
	}
	if len(list(s.alice.cookie, other)) != 0 {
		t.Fatal("key visible in a different workspace")
	}
	theirs := fmt.Sprintf("/%d", list(s.alice.cookie, path)[0].ID)
	if code, _ := s.browser(s.alice.cookie, http.MethodDelete, other+theirs, nil); code != http.StatusNoContent || len(list(s.alice.cookie, path)) != 1 {
		t.Fatal("key removed through a different workspace")
	}
	if code, _ := s.browser(s.bob.cookie, http.MethodDelete, one, nil); code != http.StatusNoContent || len(list(s.bob.cookie, path)) != 0 {
		t.Fatal("owner cannot remove key")
	}
	if code, _ := s.browser(s.bob.cookie, http.MethodPost, path, body); code != http.StatusCreated {
		t.Fatal("name not released")
	}
	if code, _ := s.browser(s.bob.cookie, http.MethodDelete, one, nil); code != http.StatusNoContent || len(list(s.bob.cookie, path)) != 1 {
		t.Fatal("stale removal deleted replacement")
	}
	s.removeFromWorkspace(s.bob.id)
	if s.scalar("SELECT count(*) FROM personal_keys WHERE user_id = ?", s.bob.id) != 0 {
		t.Fatal("keys survived membership removal")
	}
}

func TestPersonalKeyValueIsSealedAndWriteOnly(t *testing.T) {
	s, key, path := personalKeys(t)
	logs := captureSlog(t)
	probe := "synthetic probe for the personal store"
	body := map[string]string{"name": "SERVICE", "value": probe}
	before := s.scalar("SELECT count(*) FROM conversations")
	request := func(method, path string, body any, status int) string {
		t.Helper()
		rec := s.request(method, path, body, sameOrigin(s.bob.cookie))
		if rec.Code != status || strings.Contains(rec.Body.String(), probe) {
			t.Fatalf("unsafe or unexpected %s response, status %d", method, rec.Code)
		}
		return rec.Body.String()
	}
	if strings.TrimSpace(request(http.MethodPost, path, body, http.StatusCreated)) != `{"name":"SERVICE"}` {
		t.Fatal("create must return only the name")
	}
	request(http.MethodPost, path, map[string]string{"name": "SERVICE", "value": "different"}, http.StatusConflict)
	var sealed []byte
	var id int64
	if err := s.db.QueryRow("SELECT id,sealed FROM personal_keys WHERE user_id = ?", s.bob.id).Scan(&id, &sealed); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, []byte(probe)) {
		t.Fatal("plaintext in storage")
	}
	ad := func(ws, user int64, name string) []byte {
		return fmt.Appendf(nil, "personal-key:v1:%d:%d:%s", ws, user, name)
	}
	value, err := key.Open(sealed, ad(s.one, s.bob.id, "SERVICE"))
	if err != nil || string(value) != probe {
		t.Fatal("the original value was not sealed for this name and owner")
	}
	for _, wrong := range [][]byte{ad(s.two, s.bob.id, "SERVICE"), ad(s.one, s.alice.id, "SERVICE"), ad(s.one, s.bob.id, "OTHER")} {
		if _, err := key.Open(sealed, wrong); err == nil {
			t.Fatal("sealed value could move between entries")
		}
	}
	reply := request(http.MethodGet, path, nil, http.StatusOK)
	if strings.TrimSpace(reply) != fmt.Sprintf(`{"keys":[{"id":%d,"name":"SERVICE"}]}`, id) {
		t.Fatal("list must return only identifiers and names")
	}
	request(http.MethodGet, fmt.Sprintf("%s/%d", path, id), nil, http.StatusNotFound)
	request(http.MethodPost, path, map[string]string{"name": "bad name", "value": probe}, http.StatusBadRequest)
	request(http.MethodPost, path, map[string]string{"name": "VALUE", "value": "VALUE"}, http.StatusBadRequest)
	request(http.MethodPost, path, map[string]string{"name": "BIG", "value": strings.Repeat("x", (16<<10)+1)}, http.StatusBadRequest)
	request(http.MethodPost, path, map[string]string{probe: "unexpected"}, http.StatusBadRequest)
	if s.scalar("SELECT count(*) FROM conversations") != before || s.scalar("SELECT count(*) FROM conversations WHERE instr(title,?)>0", probe) != 0 {
		t.Fatal("personal save changed conversations")
	}
	audittest.NoSecrets(t, s.db, map[string]string{"personal key": probe})
	if strings.Contains(logs.String(), probe) {
		t.Fatal("value appeared in logs")
	}
}

func TestPersonalKeyRechecksMembership(t *testing.T) {
	s, _, path := personalKeys(t)
	s.hooks.BeforeBegin(func() { s.removeFromWorkspace(s.bob.id) })
	s.refused(s.bob.cookie, http.MethodPost, path, map[string]string{"name": "WORK", "value": "not stored"}, http.StatusNotFound, "workspace_not_found")
	if s.scalar("SELECT count(*) FROM personal_keys") != 0 {
		t.Fatal("removed member saved a key")
	}
}

func TestPersonalKeyRejectsCredentialLabelsAndEnforcesLimits(t *testing.T) {
	s, _, path := personalKeys(t)
	logs := captureSlog(t)
	for _, name := range []string{"ghp_" + strings.Repeat("example", 4), "ttp_" + strings.Repeat("x", 24), strings.Repeat("Word1", 8), strings.Repeat("ab12", 8), strings.Repeat("z", 65)} {
		rec := s.request(http.MethodPost, path, map[string]string{"name": name, "value": "another value"}, sameOrigin(s.bob.cookie))
		if rec.Code != http.StatusBadRequest || strings.Contains(rec.Body.String(), name) || strings.Contains(logs.String(), name) {
			t.Fatal("unsafe handling of a credential-like name")
		}
	}
	if s.scalar("SELECT count(*) FROM personal_keys") != 0 {
		t.Fatal("key-like names were stored")
	}
	s.exec(`
		WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<100)
		INSERT INTO personal_keys(workspace_id,user_id,name,sealed) SELECT ?,?, 'key_' || i, x'01' FROM n`, s.one, s.bob.id)
	s.refused(s.bob.cookie, http.MethodPost, path, map[string]string{"name": "WORK", "value": "another value"}, http.StatusConflict, "vault_limit")
}

func TestPersonalKeysDisappearWithAccount(t *testing.T) {
	s, _, path := personalKeys(t)
	p := s.invite("departing@example.com", "Departing")
	if code, _ := s.browser(p.cookie, http.MethodPost, path, map[string]string{"name": "PRIVATE", "value": "account removal canary"}); code != http.StatusCreated {
		t.Fatal("could not save key")
	}
	s.exec("DELETE FROM spaces WHERE owner_id = ?", p.id)
	s.exec("DELETE FROM users WHERE id = ?", p.id)
	if s.scalar("SELECT count(*) FROM personal_keys WHERE user_id = ?", p.id) != 0 {
		t.Fatal("keys survived account purge")
	}
}

func TestPersonalKeysStayOutOfExportsAndTools(t *testing.T) {
	key, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var tools *agenttools.Service
	s := exportStack(t, map[int64][]string{1: {"ordinary message"}}, func(o *Options) {
		o.Auth.Key = key
		tools = o.Tools
	})
	s.conversation(s.one, s.bob.id, 1, "ordinary conversation")
	path := fmt.Sprintf("/api/me/workspaces/%d/keys", s.one)
	const name = "CANARY_SERVICE_LABEL"
	const probe = "synthetic vault exclusion canary"
	if code, _ := s.browser(s.bob.cookie, http.MethodPost, path, map[string]string{"name": name, "value": probe}); code != http.StatusCreated {
		t.Fatalf("save returned %d", code)
	}
	var sealed []byte
	if err := s.db.QueryRow("SELECT sealed FROM personal_keys WHERE user_id = ?", s.bob.id).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	sharedPath := fmt.Sprintf("/api/workspaces/%d/shared-keys", s.one)
	if code, _ := s.browser(s.alice.cookie, http.MethodPost, sharedPath, map[string]any{"name": name, "source": "local", "value": probe, "users": []int64{s.bob.id}}); code != 204 {
		t.Fatalf("shared save status %d", code)
	}
	var shared []byte
	if err := s.db.QueryRow("SELECT sealed FROM workspace_keys").Scan(&shared); err != nil {
		t.Fatal(err)
	}
	for _, archive := range []map[string][]byte{unzip(t, s.export(s.bob.cookie, s.one)), unzip(t, s.workspaceExport(s.alice.cookie, s.one))} {
		if len(archive) == 0 {
			t.Fatal("missing export")
		}
		for file, data := range archive {
			for _, needle := range []string{name, probe, string(shared), base64.StdEncoding.EncodeToString(shared), string(sealed), base64.StdEncoding.EncodeToString(sealed)} {
				if strings.Contains(file, needle) || bytes.Contains(data, []byte(needle)) {
					t.Fatal("personal vault entry appeared in an export")
				}
			}
		}
	}
	ctx := context.Background()
	token, _ := s.newToken(s.bob.cookie, s.one, "MCP isolation")
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: s.mcpURL, HTTPClient: &http.Client{Transport: bearerTransport{token}}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	list, err := session.ListTools(ctx, nil)
	if err != nil || len(list.Tools) == 0 {
		t.Fatal("could not list MCP tools")
	}
	for _, tool := range list.Tools {
		if strings.Contains(tool.Description, name) || strings.Contains(tool.Description, probe) {
			t.Fatal("MCP description contains a vault entry")
		}
	}
	caller := agenttools.Caller{Workspace: s.one, User: s.bob.id}
	for _, tool := range []string{"get_secret", "read_secret", "list_secrets", "get_personal_key", "read_vault_key", "read_doc"} {
		args := map[string]any{"name": name}
		if tool == "read_doc" {
			args = map[string]any{"space_id": s.bob.private, "path": name}
		}
		encoded, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		reply, err := tools.Call(ctx, caller, tool, encoded)
		if err == nil || bytes.Contains(reply, []byte(probe)) || strings.Contains(err.Error(), probe) {
			t.Fatalf("agent could access a personal key through %s", tool)
		}
		result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: tool, Arguments: args})
		if err == nil && !result.IsError {
			t.Fatalf("MCP could access a personal key through %s", tool)
		}
		payload, marshalErr := json.Marshal(result)
		if marshalErr != nil || bytes.Contains(payload, []byte(probe)) || (err != nil && strings.Contains(err.Error(), probe)) {
			t.Fatal("MCP leaked a personal key")
		}
	}
}

func TestPersonalKeySavesAndDeletionsAreAuditedWithoutTheKey(t *testing.T) {
	s, _, path := personalKeys(t)
	probe := "audit probe for the personal store"
	body := map[string]string{"name": "SERVICE_AUDIT", "value": probe}
	events := func(action string) int64 { return s.auditCount(action) }

	if code, _ := s.browser(s.bob.cookie, http.MethodPost, path, map[string]string{"name": "bad name", "value": probe}); code != http.StatusBadRequest {
		t.Fatalf("invalid save returned %d", code)
	}
	s.exec(`
		WITH RECURSIVE n(i) AS (VALUES(1) UNION ALL SELECT i+1 FROM n WHERE i<100)
		INSERT INTO personal_keys(workspace_id,user_id,name,sealed) SELECT ?,?, 'key_' || i, x'01' FROM n`, s.one, s.bob.id)
	s.refused(s.bob.cookie, http.MethodPost, path, map[string]string{"name": "WORK", "value": "x"}, http.StatusConflict, "vault_limit")
	s.exec("DELETE FROM personal_keys")
	if events("personal_key_saved")+events("personal_key_deleted") != 0 {
		t.Fatal("a refused request recorded an event")
	}

	if code, _ := s.browser(s.bob.cookie, http.MethodPost, path, body); code != http.StatusCreated {
		t.Fatal("could not save key")
	}
	var id int64
	if err := s.db.QueryRow("SELECT id FROM personal_keys WHERE user_id = ?", s.bob.id).Scan(&id); err != nil {
		t.Fatal(err)
	}
	var workspace, actor, target int64
	var targetType, details string
	if err := s.db.QueryRow(`SELECT workspace_id, actor_id, target_type, target_id, details FROM audit_events WHERE action = 'personal_key_saved'`).
		Scan(&workspace, &actor, &targetType, &target, &details); err != nil {
		t.Fatalf("the save recorded no event: %v", err)
	}
	if workspace != s.one || actor != s.bob.id || targetType != "personal_key" || target != id || details != "{}" {
		t.Fatalf("event = %d %d %s %d %s", workspace, actor, targetType, target, details)
	}

	if code, _ := s.browser(s.bob.cookie, http.MethodPost, path, map[string]string{"name": "SERVICE_AUDIT", "value": "different value"}); code != http.StatusConflict {
		t.Fatal("a duplicate name was accepted")
	}
	if events("personal_key_saved") != 1 {
		t.Fatal("a refused duplicate recorded an event")
	}

	other := fmt.Sprintf("/api/me/workspaces/%d/keys/%d", s.two, id)
	if code, _ := s.browser(s.alice.cookie, http.MethodDelete, other, nil); code != http.StatusNoContent || events("personal_key_deleted") != 0 {
		t.Fatal("a delete through another workspace recorded an event")
	}
	if code, _ := s.browser(s.alice.cookie, http.MethodDelete, fmt.Sprintf("%s/%d", path, id), nil); code != http.StatusNoContent || events("personal_key_deleted") != 0 {
		t.Fatal("another member's delete recorded an event")
	}
	if code, _ := s.browser(s.bob.cookie, http.MethodDelete, fmt.Sprintf("%s/%d", path, id), nil); code != http.StatusNoContent {
		t.Fatal("could not delete key")
	}
	if code, _ := s.browser(s.bob.cookie, http.MethodDelete, fmt.Sprintf("%s/%d", path, id), nil); code != http.StatusNoContent {
		t.Fatal("deleting twice failed")
	}
	if events("personal_key_deleted") != 1 {
		t.Fatalf("%d deletion events, want 1", events("personal_key_deleted"))
	}
	var deletedTarget int64
	var created sql.NullString
	if err := s.db.QueryRow(`SELECT target_id, target_created_at FROM audit_events WHERE action = 'personal_key_deleted'`).Scan(&deletedTarget, &created); err != nil || deletedTarget != id || !created.Valid {
		t.Fatalf("deletion event = %d %v %v", deletedTarget, created, err)
	}
	audittest.NoSecrets(t, s.db, map[string]string{"personal key value": probe, "personal key name": "SERVICE_AUDIT"})
}

func TestSharedKeyGrants(t *testing.T) {
	s, _, _ := personalKeys(t)
	logs := captureSlog(t)
	path := fmt.Sprintf("/api/workspaces/%d/shared-keys", s.one)
	const probe = "synthetic-workspace-canary"
	const endpoint = "https://example.org/mcp"
	body := map[string]any{"name": "SYNC_WORK", "source": "local", "value": probe, "header": "bearer", "endpoint": endpoint, "tool": "sync", "users": []int64{s.bob.id}}
	request := func(cookie, method, path string, body any, status int) string {
		t.Helper()
		r := s.request(method, path, body, sameOrigin(cookie))
		if r.Code != status || strings.Contains(r.Body.String(), probe) || strings.Contains(r.Body.String(), endpoint) {
			t.Fatalf("unexpected %s status %d (want %d) or unsafe body", method, r.Code, status)
		}
		return r.Body.String()
	}
	list := func() []vault.SharedEntry {
		var l vault.SharedList
		if err := json.Unmarshal([]byte(request(s.alice.cookie, "GET", path, nil, 200)), &l); err != nil {
			t.Fatal(err)
		}
		nonnull.Require(t, l)
		return l.Keys
	}
	events := func() int64 { return s.scalar("SELECT count(*) FROM audit_events WHERE action LIKE 'shared_key_%'") }
	token, _ := s.newToken(s.alice.cookie, s.one, "admin")
	for _, method := range []string{"GET", "POST", "PATCH", "DELETE"} {
		url := path
		if method == "PATCH" || method == "DELETE" {
			url += "/1"
		}
		request(s.bob.cookie, method, url, nil, 403)
		if code, _ := s.api(token, method, url, nil); code != 403 {
			t.Fatalf("token %s status %d", method, code)
		}
	}
	body["users"] = []int64{s.bob.id, 9999999}
	request(s.alice.cookie, "POST", path, body, 409)
	body["users"] = []int64{s.bob.id}
	for _, bad := range []string{"http://example.org", "https://example.org/?key=test", "https://a@example.org", "https://example.org/#a", "file:///etc/example"} {
		body["endpoint"] = bad
		request(s.alice.cookie, "POST", path, body, 400)
	}
	body["endpoint"] = endpoint
	if events() != 0 || len(list()) != 0 {
		t.Fatal("refusal mutated state")
	}
	request(s.alice.cookie, "POST", path, body, 204)
	first := list()[0]
	if !first.Connector || first.Source != "local" || first.Name != "SYNC_WORK" || len(first.Users) != 1 || first.Users[0] != s.bob.id || events() != 1 {
		t.Fatal("creation did not store grant or audit")
	}
	if s.scalar("SELECT count(*) FROM workspace_keys WHERE instr(sealed,?)>0", probe) != 0 {
		t.Fatal("unsealed key")
	}
	one := fmt.Sprintf("%s/%d", path, first.ID)
	request(s.alice.cookie, "DELETE", fmt.Sprintf("/api/workspaces/%d/shared-keys/%d", s.two, first.ID), nil, 409)
	request(s.alice.cookie, "PATCH", one, map[string]any{"version": first.Version, "users": []int64{s.carol.id}, "endpoint": "https://other.example.org"}, 400)
	patch := map[string]any{"version": first.Version, "users": []int64{s.carol.id}}
	request(s.alice.cookie, "PATCH", one, patch, 204)
	request(s.alice.cookie, "PATCH", one, patch, 409)
	if got := list()[0]; len(got.Users) != 1 || got.Users[0] != s.carol.id || events() != 2 {
		t.Fatal("wrong replacement or audit")
	}
	s.removeFromWorkspace(s.carol.id)
	if len(list()[0].Users) != 0 {
		t.Fatal("departed user's access survived")
	}
	request(s.alice.cookie, "DELETE", one, nil, 204)
	if len(list()) != 0 || events() != 3 {
		t.Fatal("delete or audit failed")
	}
	audittest.NoSecrets(t, s.db, map[string]string{"value": probe, "endpoint": endpoint, "label": "SYNC_WORK"})
	if strings.Contains(logs.String(), probe) {
		t.Fatal("value in log")
	}
}

func TestSharedKeyAdminRechecked(t *testing.T) {
	s, _, _ := personalKeys(t)
	path := fmt.Sprintf("/api/workspaces/%d/shared-keys", s.one)
	s.hooks.BeforeBegin(func() {
		s.exec("UPDATE memberships SET role='member' WHERE user_id=? AND workspace_id=?", s.alice.id, s.one)
	})
	s.refused(s.alice.cookie, http.MethodPost, path, map[string]any{"name": "WORK", "source": "local", "value": "synthetic"}, 403, "admin_only")
	if s.scalar("SELECT count(*) FROM workspace_keys") != 0 {
		t.Fatal("former admin saved a key")
	}
}

func TestSharedKeyChangeKeepsADisabledMembersGrant(t *testing.T) {
	s, _, _ := personalKeys(t)
	path := fmt.Sprintf("/api/workspaces/%d/shared-keys", s.one)
	body := map[string]any{"name": "SYNC_WORK", "source": "local", "value": "synthetic-workspace-canary", "header": "bearer", "endpoint": "https://example.org/mcp", "tool": "sync", "users": []int64{s.bob.id, s.carol.id}}
	if r := s.request("POST", path, body, sameOrigin(s.alice.cookie)); r.Code != 204 {
		t.Fatalf("create status %d", r.Code)
	}
	list := func() vault.SharedEntry {
		t.Helper()
		var l vault.SharedList
		r := s.request("GET", path, nil, sameOrigin(s.alice.cookie))
		if err := json.Unmarshal(r.Body.Bytes(), &l); err != nil || len(l.Keys) != 1 {
			t.Fatalf("list %d %v", r.Code, err)
		}
		return l.Keys[0]
	}
	s.exec(`UPDATE users SET disabled_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now') WHERE id = ?`, s.bob.id)
	key := list()
	one := fmt.Sprintf("%s/%d", path, key.ID)
	if r := s.request("PATCH", one, map[string]any{"version": key.Version, "users": []int64{s.bob.id}}, sameOrigin(s.alice.cookie)); r.Code != 204 {
		t.Fatalf("revoking carol beside disabled bob: status %d", r.Code)
	}
	if got := list(); len(got.Users) != 1 || got.Users[0] != s.bob.id {
		t.Fatalf("users %v, want only bob", got.Users)
	}
	s.exec(`UPDATE users SET disabled_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now') WHERE id = ?`, s.carol.id)
	key = list()
	if r := s.request("PATCH", one, map[string]any{"version": key.Version, "users": []int64{s.bob.id, s.carol.id}}, sameOrigin(s.alice.cookie)); r.Code != 409 {
		t.Fatalf("new grant to a disabled member: status %d, want 409", r.Code)
	}
}

func TestConnectorAnswerPermission(t *testing.T) {
	s, _, _ := personalKeys(t)
	path := fmt.Sprintf("/api/workspaces/%d/shared-keys", s.one)
	body := map[string]any{"name": "LOOKUP", "source": "local", "value": "workspace-test-canary", "header": "bearer", "endpoint": "https://example.org/mcp", "tool": "lookup", "users": []int64{s.bob.id}}
	if code, _ := s.browser(s.alice.cookie, "POST", path, body); code != 204 {
		t.Fatal(code)
	}
	url := path + "/1/answers"
	decision := map[string]any{"version": 1, "enabled": true}
	expectDecision := func(cookie string, status int) {
		t.Helper()
		if code, _ := s.browser(cookie, "PUT", url, decision); code != status {
			t.Fatalf("got %d, want %d", code, status)
		}
	}
	expectDecision(s.alice.cookie, 400)
	decision["accept_risk"] = true
	expectDecision(s.bob.cookie, 403)
	token, _ := s.newToken(s.alice.cookie, s.one, "admin")
	if code, _ := s.api(token, "PUT", url, decision); code != 403 {
		t.Fatal(code)
	}
	if s.auditCount("connector_answers_changed") != 0 || s.scalar("SELECT count(*) FROM workspace_keys WHERE answer_pin IS NOT NULL") != 0 {
		t.Fatal("granted without confirmation")
	}
	expectDecision(s.alice.cookie, 204)
	expectDecision(s.alice.cookie, 409)
	decision["version"] = 2
	decision["enabled"] = false
	expectDecision(s.alice.cookie, 204)
	if s.auditCount("connector_answers_changed") != 2 || s.scalar("SELECT count(*) FROM workspace_keys WHERE answer_pin IS NOT NULL") != 0 {
		t.Fatal("wrong audit or state")
	}
}
