package mcpserver

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/integrations"
)

type connectedFiles struct {
	connected map[[2]int64]int64
	users     []int64
}

func (p *connectedFiles) connection(workspace, user, integration int64) error {
	p.users = append(p.users, user)
	if p.connected[[2]int64{workspace, user}] != integration {
		return apierr.New(http.StatusNotFound, apierr.CodeFilesNotConnected, "files connection not found")
	}
	return nil
}

func (p *connectedFiles) FileSources(_ context.Context, workspace, user int64) ([]integrations.FileSource, error) {
	p.users = append(p.users, user)
	if id, ok := p.connected[[2]int64{workspace, user}]; ok {
		return []integrations.FileSource{{ID: id}}, nil
	}
	return []integrations.FileSource{}, nil
}

func (p *connectedFiles) SearchFiles(_ context.Context, workspace, integration, user int64, _, _ string) (integrations.FileList, error) {
	if err := p.connection(workspace, user, integration); err != nil {
		return integrations.FileList{}, err
	}
	return integrations.FileList{Items: []integrations.FileItem{{ID: "abc", Name: "Carol's plan"}}}, nil
}

func (p *connectedFiles) ReadFile(_ context.Context, workspace, integration, user int64, _ string) (string, error) {
	if err := p.connection(workspace, user, integration); err != nil {
		return "", err
	}
	return "Carol's plan text", nil
}

func TestMCPTokenFileToolsFollowOwnerAndScope(t *testing.T) {
	f := newFixture(t)
	var carol int64
	if err := f.db.QueryRow(`INSERT INTO users (email, name, password_hash) VALUES ('carol@example.com', 'Carol', 'x') RETURNING id`).Scan(&carol); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, f.wsA, carol); err != nil {
		t.Fatal(err)
	}
	token := func(raw string, user int64, fileTools, auditRead int, assistant any) {
		t.Helper()
		sum := sha256.Sum256([]byte(raw))
		if _, err := f.db.Exec(`INSERT INTO access_tokens (user_id, workspace_id, name, token_hash, file_tools, audit_read, assistant) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			user, f.wsA, raw, hex.EncodeToString(sum[:]), fileTools, auditRead, assistant); err != nil {
			t.Fatal(err)
		}
	}
	const (
		tokenCarol     = auth.AccessTokenPrefix + "fake-token-of-carol-in-one"
		tokenOff       = auth.AccessTokenPrefix + "fake-token-of-alice-without-files"
		tokenAssistant = auth.AccessTokenPrefix + "fake-token-of-alice-assistant"
		tokenAudit     = auth.AccessTokenPrefix + "fake-token-of-alice-audit"
	)
	token(tokenCarol, carol, 1, 0, nil)
	token(tokenOff, f.userA, 0, 0, nil)
	grant, err := (&auth.AssistantGrant{Open: "ask", Change: true, Files: true, Routines: true, Shared: true, Skills: true, Questions: true, TurnFiles: true, Attach: true, Waiting: true, Load: true}).Value()
	if err != nil {
		t.Fatal(err)
	}
	token(tokenAssistant, f.userA, 1, 0, grant)
	if _, err := f.db.Exec(`UPDATE memberships SET role = 'admin' WHERE workspace_id = ? AND user_id = ?`, f.wsA, f.userA); err != nil {
		t.Fatal(err)
	}
	token(tokenAudit, f.userA, 1, 1, nil)

	files := &connectedFiles{connected: map[[2]int64]int64{{f.wsA, carol}: 7}}
	tools := agenttools.New(agenttools.Options{DB: f.db, FileService: files, Policy: agentpolicy.New(f.db)})
	h := New("test", auth.New(f.db, auth.Options{HashParams: auth.Params{Memory: 64, Time: 1, Threads: 1}}), tools)
	fileTools := []string{"list_file_sources", "search_files", "read_file"}
	calls := map[string]map[string]any{
		"list_file_sources": {},
		"search_files":      {"integration": 7, "query": "plan"},
		"read_file":         {"ref": "drive:7:abc"},
	}
	listed := func(raw string) []string {
		t.Helper()
		got := names(listTools(t, h, raw))
		var out []string
		for _, name := range fileTools {
			if slices.Contains(got, name) {
				out = append(out, name)
			}
		}
		if !slices.Contains(got, "list_spaces") {
			t.Fatalf("tools/list = %v, without list_spaces", got)
		}
		return out
	}

	if got := listed(tokenCarol); len(got) != len(fileTools) {
		t.Fatalf("a token with the file tools lists %v", got)
	}
	for name, args := range calls {
		if _, refused, text := callTool(t, h, tokenCarol, name, args); refused || !strings.Contains(text, "7") && !strings.Contains(text, "Carol") {
			t.Fatalf("%s through Carol's own connection = %v %q", name, refused, text)
		}
	}
	if slices.ContainsFunc(files.users, func(u int64) bool { return u != carol }) {
		t.Fatalf("Carol's token reached the file service as %v", files.users)
	}

	files.users = nil
	if got := listed(tokenA); len(got) != len(fileTools) {
		t.Fatalf("an existing token lists %v, want the file tools as before", got)
	}
	if _, refused, text := callTool(t, h, tokenA, "list_file_sources", calls["list_file_sources"]); refused || strings.Contains(text, "7") {
		t.Fatalf("Alice, who has no connection, lists %q (refused %v)", text, refused)
	}
	for _, name := range []string{"search_files", "read_file"} {
		if _, refused, text := callTool(t, h, tokenA, name, calls[name]); !refused || !strings.Contains(text, string(apierr.CodeFilesNotConnected)) || strings.Contains(text, "Carol") {
			t.Fatalf("%s with Carol's integration through Alice's token = %v %q", name, refused, text)
		}
	}
	if len(files.users) != len(fileTools) || slices.ContainsFunc(files.users, func(u int64) bool { return u != f.userA }) {
		t.Fatalf("Alice's token reached the file service as %v, want only Alice", files.users)
	}

	files.users = nil
	for _, raw := range []string{tokenOff, tokenAssistant} {
		if got := listed(raw); len(got) != 0 {
			t.Errorf("a token without the file tools lists %v", got)
		}
		want := string(apierr.CodeTokenFileToolsOff)
		if raw == tokenAssistant {
			want = "unknown tool"
		}
		for name, args := range calls {
			if _, refused, text := callTool(t, h, raw, name, args); !refused || !strings.Contains(text, want) {
				t.Errorf("%s through a token without the file tools = %v %q, want %q", name, refused, text, want)
			}
		}
	}
	if len(files.users) != 0 {
		t.Fatalf("a token without the file tools reached the file service as %v", files.users)
	}
	if rec := rpc(t, h, tokenAudit, "tools/list", map[string]any{}); rec.Code != http.StatusForbidden {
		t.Fatalf("an audit:read token's tools/list = %d", rec.Code)
	}
	if _, refused, _ := callTool(t, h, tokenAudit, "list_file_sources", map[string]any{}); !refused || len(files.users) != 0 {
		t.Fatal("an audit:read token reached the file tools")
	}
}
