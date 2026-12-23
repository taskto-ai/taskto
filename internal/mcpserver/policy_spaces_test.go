package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentpolicy/policytest"
	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
)

func (f *fixture) deniedSpace(t *testing.T) (denied, open int64) {
	t.Helper()
	if _, err := f.db.Exec(`UPDATE memberships SET role = 'admin' WHERE user_id = ?`, f.userA); err != nil {
		t.Fatal(err)
	}
	make := func(name string) int64 {
		var id int64
		if err := f.db.QueryRow(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', ?) RETURNING id`, f.wsA, name).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if _, err := f.db.Exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, id, f.userA); err != nil {
			t.Fatal(err)
		}
		return id
	}
	denied, open = make("Denied"), make("Open")
	policytest.PutDeniedSpaces(t, f.db, f.policy, f.wsA, f.userA, denied)
	return denied, open
}

func (f *fixture) assistant(t *testing.T) *agenttools.Assistant {
	t.Helper()
	grant := &auth.AssistantGrant{Open: "ask", Change: true, Files: true, Routines: true, Shared: true, Skills: true, Questions: true, TurnFiles: true, Attach: true, Waiting: true, Load: true}
	value, err := grant.Value()
	if err != nil {
		t.Fatal(err)
	}
	token := auth.Token{WorkspaceID: f.wsA, Assistant: grant}
	if err := f.db.QueryRow(`INSERT INTO access_tokens (user_id, workspace_id, name, token_hash, assistant) VALUES (?, ?, 'assistant', 'assistant-hash', ?) RETURNING id, scope_revision`,
		f.userA, f.wsA, value).Scan(&token.ID, &token.ScopeRevision); err != nil {
		t.Fatal(err)
	}
	accounts := auth.New(f.db, auth.Options{HashParams: auth.Params{Memory: 64, Time: 1, Threads: 1}})
	return &agenttools.Assistant{AssistantClient: auth.AssistantClient{Accounts: accounts, User: f.userA, Token: token}}
}

func TestEverySurfaceRefusesADeniedSpace(t *testing.T) {
	f := newFixture(t)
	denied, open := f.deniedSpace(t)
	assistant := f.assistant(t)
	assistants := transport(func(*http.Request) *mcp.Server { return assistantServer("test", f.tools, assistant) }, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			caller := agenttools.Caller{Workspace: f.wsA, User: f.userA, Assistant: assistant}
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), callerKey{}, caller)))
		})
	})
	rig := newNodeRig(t)
	rig.f = f
	rig.h = ForNodes("test", f.tools).Bind(func(context.Context, string, json.RawMessage) (agenttools.Caller, error) {
		return agenttools.Caller{Workspace: f.wsA, User: f.userA}, nil
	})
	turns := f.forTurns(false, f.callerA)
	calls := map[string]func(space int64) (bool, string){
		"an access token's /mcp": func(space int64) (bool, string) {
			_, refused, text := callTool(t, f.endpoint, tokenA, "list_boards", map[string]any{"space_id": space})
			return refused, text
		},
		"a turn's /cli-mcp": func(space int64) (bool, string) {
			_, refused, text := callTool(t, turns, "turn", "list_boards", map[string]any{"space_id": space})
			return refused, text
		},
		"an assistant's token": func(space int64) (bool, string) {
			_, refused, text := callTool(t, assistants, "", "list_docs", map[string]any{"space_id": space})
			return refused, text
		},
		"a paired computer": func(space int64) (bool, string) {
			text, isError := resultText(t, rig.post(t, toolCall(1, "list_boards", fmt.Sprintf(`{"space_id":%d}`, space)), "application/json"))
			return isError, text
		},
	}
	for name, call := range calls {
		refused, text := call(denied)
		if !refused || !strings.Contains(text, string(apierr.CodeAgentSpaceDenied)) {
			t.Errorf("%s on a denied space: refused %v, %q", name, refused, text)
		}
		if refused, text := call(open); refused {
			t.Errorf("%s on a space that is not denied: %q", name, text)
		}
		if refused, text := call(f.spaceA); refused {
			t.Errorf("%s on the person's own space: %q", name, text)
		}
	}
	if got := policytest.Denials(t, f.db, f.userA, agentpolicy.ReasonSpace); got != int64(len(calls)) {
		t.Fatalf("%d refusals counted, want %d", got, len(calls))
	}
}

func TestADeniedSpaceOfOneWorkspaceIsNotDeniedForAnotherWorkspacesToken(t *testing.T) {
	f := newFixture(t)
	f.deniedSpace(t)
	if _, refused, text := callTool(t, f.endpoint, tokenB, "list_boards", map[string]any{"space_id": f.spaceB}); refused {
		t.Fatalf("another workspace's token was refused: %q", text)
	}
}
