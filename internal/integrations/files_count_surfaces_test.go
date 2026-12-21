package integrations_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/audit/audittest"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/integrations"
	"taskto.ai/taskto/internal/mcpserver"
)

const (
	ownerToken = auth.AccessTokenPrefix + "probe-token-of-the-owner"
	otherToken = auth.AccessTokenPrefix + "probe-token-of-the-other"
	offToken   = auth.AccessTokenPrefix + "probe-token-without-file-tools"
)

func mcpCall(t *testing.T, h http.Handler, token, name string, args map[string]any) (bool, string) {
	t.Helper()
	msg, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}})
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, mcpserver.Path, bytes.NewReader(msg))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	r.Header.Set("MCP-Protocol-Version", "2025-06-18")
	r.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Code != http.StatusOK {
		return true, rec.Body.String()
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
		t.Fatalf("%s: %s (%v)", name, rec.Body, err)
	}
	if reply.Error != nil {
		return true, reply.Error.Message
	}
	if len(reply.Result.Content) != 1 {
		t.Fatalf("%s: %s", name, rec.Body)
	}
	return reply.Result.IsError, reply.Result.Content[0].Text
}

func TestAnAgentToolAndAnMCPCallCountACloudFileOnceAndARefusedOneNever(t *testing.T) {
	f := integrations.NewCountsFixture(t)
	ctx := t.Context()
	for _, tk := range []struct {
		raw   string
		user  int64
		files int
	}{{ownerToken, f.Owner, 1}, {otherToken, f.Other, 1}, {offToken, f.Owner, 0}} {
		sum := sha256.Sum256([]byte(tk.raw))
		if _, err := f.DB.Exec(`INSERT INTO access_tokens (user_id, workspace_id, name, token_hash, file_tools) VALUES (?, ?, 'agent', ?, ?)`, tk.user, f.Workspace, hex.EncodeToString(sum[:]), tk.files); err != nil {
			t.Fatal(err)
		}
	}
	var conv, sharedConv, racedConv int64
	for _, id := range []*int64{&conv, &sharedConv, &racedConv} {
		if err := f.DB.QueryRow(`INSERT INTO conversations (workspace_id, owner_id, agent_id) VALUES (?, ?, 9000 + (SELECT count(*) FROM conversations)) RETURNING id`, f.Workspace, f.Owner).Scan(id); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.DB.Exec(`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'viewer')`, sharedConv, f.Other); err != nil {
		t.Fatal(err)
	}
	tools := agenttools.New(agenttools.Options{DB: f.DB, Access: access.New(f.DB, nil), FileService: f.Svc, Policy: agentpolicy.New(f.DB), Gate: conversations.NewGate()})
	endpoint := mcpserver.New("test", auth.New(f.DB, auth.Options{HashParams: auth.Params{Memory: 64, Time: 1, Threads: 1}}), tools)
	search := map[string]any{"integration": f.Integration, "query": integrations.ProbeQuery}
	read := map[string]any{"ref": fmt.Sprintf("drive:%d:%s", f.Integration, integrations.ProbeFileID)}
	asJSON := func(v map[string]any) json.RawMessage {
		raw, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	want := map[string]int64{}
	expect := func(step string) {
		t.Helper()
		if got := f.Counts(f.Owner); !maps.Equal(got, want) {
			t.Fatalf("%s: the owner's counts = %v, want %v", step, got, want)
		}
		if got := f.Counts(f.Other); len(got) != 0 {
			t.Fatalf("%s: the other member's counts = %v", step, got)
		}
	}

	owner := agenttools.Caller{Workspace: f.Workspace, User: f.Owner, Conversation: conv}
	if _, err := tools.Call(ctx, owner, "search_files", asJSON(search)); err != nil {
		t.Fatal(err)
	}
	want["file_search:google_drive"] = 1
	expect("the agent's search")
	out, err := tools.Call(ctx, owner, "read_file", asJSON(read))
	if err != nil || !strings.Contains(string(out), integrations.ProbeContent) {
		t.Fatalf("the agent's read = %s, %v", out, err)
	}
	want["file_read:google_drive"] = 1
	expect("the agent's read")

	if refused, text := mcpCall(t, endpoint, ownerToken, "search_files", search); refused {
		t.Fatalf("MCP search = %s", text)
	}
	want["file_search:google_drive"] = 2
	expect("the MCP search")
	var paged struct {
		Next string `json:"next"`
	}
	out, err = tools.Call(ctx, owner, "search_files", asJSON(search))
	if err != nil || json.Unmarshal(out, &paged) != nil || paged.Next == "" {
		t.Fatalf("a search with more pages = %s, %v", out, err)
	}
	want["file_search:google_drive"] = 3
	next := map[string]any{"integration": f.Integration, "query": integrations.ProbeQuery, "page": paged.Next}
	if _, err := tools.Call(ctx, owner, "search_files", asJSON(next)); err != nil {
		t.Fatal(err)
	}
	if refused, text := mcpCall(t, endpoint, ownerToken, "search_files", next); refused {
		t.Fatalf("MCP next page = %s", text)
	}
	expect("the next pages of a search")
	if refused, text := mcpCall(t, endpoint, ownerToken, "read_file", read); refused || !strings.Contains(text, integrations.ProbeContent) {
		t.Fatalf("MCP read = %v %s", refused, text)
	}
	want["file_read:google_drive"] = 2
	expect("the MCP read")

	if _, err := tools.Call(ctx, agenttools.Caller{Workspace: f.Workspace, User: f.Owner, Conversation: sharedConv}, "read_file", asJSON(read)); err == nil {
		t.Fatal("a conversation another member reads read a cloud file")
	}
	missing := map[string]any{"ref": fmt.Sprintf("drive:%d:%s", f.Integration, integrations.ProbeMissingID)}
	if _, err := tools.Call(ctx, owner, "read_file", asJSON(missing)); err == nil {
		t.Fatal("the agent read a missing file")
	}
	if refused, _ := mcpCall(t, endpoint, ownerToken, "read_file", missing); !refused {
		t.Fatal("MCP read a missing file")
	}
	if refused, _ := mcpCall(t, endpoint, otherToken, "read_file", read); !refused {
		t.Fatal("another member's token read the owner's file")
	}
	if refused, _ := mcpCall(t, endpoint, otherToken, "search_files", search); !refused {
		t.Fatal("another member's token searched the owner's source")
	}
	for _, call := range []struct {
		tool string
		args map[string]any
	}{{"search_files", search}, {"read_file", read}} {
		if refused, text := mcpCall(t, endpoint, offToken, call.tool, call.args); !refused || strings.Contains(text, integrations.ProbeContent) {
			t.Fatalf("a token with the file tools off ran %s: %s", call.tool, text)
		}
		if _, err := tools.Call(ctx, agenttools.Caller{Workspace: f.Workspace, User: f.Owner, FileToolsOff: true}, call.tool, asJSON(call.args)); err == nil {
			t.Fatalf("a caller with the file tools off ran %s", call.tool)
		}
	}
	f.DuringRead(func() {
		if _, err := f.DB.Exec(`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'viewer')`, racedConv, f.Other); err != nil {
			t.Error(err)
		}
	})
	out, err = tools.Call(ctx, agenttools.Caller{Workspace: f.Workspace, User: f.Owner, Conversation: racedConv}, "read_file", asJSON(read))
	f.DuringRead(nil)
	if err == nil || strings.Contains(string(out), integrations.ProbeContent) {
		t.Fatalf("a read whose conversation was shared while the provider answered = %s, %v", out, err)
	}
	expect("the refused calls")

	audittest.NoSecrets(t, f.DB, f.Probes)
	audittest.NoSecretsIn(t, []byte(f.Logs()), f.Probes)
}
