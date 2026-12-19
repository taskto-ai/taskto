//go:build unix

package cliaccounts

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

func (e *turnEnv) addParticipant(conv int64) {
	e.t.Helper()
	if _, err := e.db.Exec(`INSERT INTO conversation_members (conversation_id, user_id, role, added_by) VALUES (?, ?, 'participant', ?)`,
		conv, e.other.id, e.owner.id); err != nil {
		e.t.Fatal(err)
	}
}

func (e *turnEnv) removeParticipants(conv int64) {
	e.t.Helper()
	if _, err := e.db.Exec(`DELETE FROM conversation_members WHERE conversation_id = ?`, conv); err != nil {
		e.t.Fatal(err)
	}
	// Model the conversation service confirming no shared turns remain.
	if _, err := e.db.Exec(`UPDATE conversations SET tools_held = 0 WHERE id = ?`, conv); err != nil {
		e.t.Fatal(err)
	}
}

func TestACLITurnIsRefusedInAConversationOthersPostIn(t *testing.T) {
	e := newTurnEnv(t)
	conv := e.conversation(e.owner)
	body := turnBody{Turn: "t", CLI: "claude", Model: "default", Prompt: ""}
	e.addParticipant(conv)

	for _, path := range []string{"/cli/turn", "/cli/stop", "/cli/wait"} {
		if code, _, _ := e.post(conv, path, body); code != http.StatusForbidden {
			t.Errorf("%s while a participant exists: %d, want 403", path, code)
		}
	}
	if turns := clitest.Calls(t, e.dirs(e.owner.id).Config(cliworker.Claude)); len(turns) != 0 {
		t.Fatalf("a CLI ran %d times for a conversation others post in", len(turns))
	}

	e.removeParticipants(conv)
	if code, _, _ := e.post(conv, "/cli/turn", body); code != http.StatusBadRequest {
		t.Fatalf("after the participant left the request reaches its own checks: %d", code)
	}
}

func TestAProxyTokenIsRefusedInAConversationOthersPostIn(t *testing.T) {
	e := newTurnEnv(t)
	p := newProvider(t)
	a := e.owner.addShared(e.ws, cliworker.Codex, p.URL)
	conv := e.conversation(e.owner)
	token, err := e.svc.mintToken(proxyClaims{Account: a.ID, User: e.owner.id, Identity: e.acct(e.owner.id).Identity, Workspace: e.ws, Conversation: conv, Turn: "c1-t"})
	if err != nil {
		t.Fatal(err)
	}
	e.addParticipant(conv)

	if res := proxyCall(t, e, token, "/cli-proxy/v1/responses"); res.StatusCode != http.StatusForbidden {
		t.Fatalf("a participant's conversation through the proxy: %d, want 403", res.StatusCode)
	}
	if n := len(p.requests()); n != 0 {
		t.Fatalf("the workspace's key reached the provider %d times", n)
	}

	e.removeParticipants(conv)
	if res := proxyCall(t, e, token, "/cli-proxy/v1/responses"); res.StatusCode != http.StatusOK {
		t.Fatalf("after the participant left: %d", res.StatusCode)
	}
}

func TestAToolsTokenIsRefusedInAConversationOthersPostIn(t *testing.T) {
	e := newToolsEnv(t)
	conv := e.conversation(e.owner)
	dirs := e.dirs(e.owner.id)
	clitest.SignIn(t, "claude", dirs.Config(cliworker.Claude))
	clitest.WriteScenario(t, dirs.Config(cliworker.Claude), clitest.Scenario{SleepMS: 20000})
	id := fmt.Sprintf("c%d-running", conv)
	if _, _, err := e.worker.Start(cliworker.TurnSpec{ID: id, User: e.owner.id, Identity: e.acct(e.owner.id).Identity, CLI: cliworker.Claude, Conversation: conv,
		Session: "00000000-0000-4000-8000-000000000042", Prompt: "work"}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.worker.Stop(id) })
	token, err := e.svc.mintToolsToken(toolsClaims{User: e.owner.id, Identity: e.acct(e.owner.id).Identity, Workspace: e.ws, Conversation: conv, Turn: id})
	if err != nil {
		t.Fatal(err)
	}
	caller := func() (agenttools.Caller, int) {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodPost, ToolsPath, bytes.NewReader(nil))
		r.Header.Set("Authorization", "Bearer "+token)
		c, err := e.svc.ToolsCaller(r)
		var refused *agenttools.Refusal
		if errors.As(err, &refused) {
			return c, refused.Status
		}
		if err != nil {
			t.Fatal(err)
		}
		return c, http.StatusOK
	}

	if _, status := caller(); status != http.StatusOK {
		t.Fatalf("before anyone else could post: %d", status)
	}
	e.addParticipant(conv)
	if c, status := caller(); status != http.StatusForbidden || !reflect.DeepEqual(c, agenttools.Caller{}) {
		t.Fatalf("a running turn's token after a participant joined: %d %+v, want 403 and no caller", status, c)
	}
	e.removeParticipants(conv)
	if _, status := caller(); status != http.StatusOK {
		t.Fatalf("after the participant left: %d", status)
	}
}
