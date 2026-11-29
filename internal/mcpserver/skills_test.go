package mcpserver

import (
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/apierr"
)

func TestSkillToolsActForTheTokensUserOnEverySurface(t *testing.T) {
	f := newFixture(t)
	mine := func(ws, user int64, name string) {
		t.Helper()
		_, err := f.db.Exec(`INSERT INTO skills (workspace_id, scope, user_id, name, title, description, body, created_by)
			VALUES (?, 'user', ?, ?, 'Title', 'when to use it', ?, ?)`, ws, user, name, "the body of "+name, user)
		if err != nil {
			t.Fatal(err)
		}
	}
	mine(f.wsA, f.userA, "alice-private")
	mine(f.wsB, f.userB, "bob-private")

	for _, h := range []struct {
		name     string
		endpoint http.Handler
		token    string
	}{{"access token", f.endpoint, tokenA}, {"cli turn", f.forTurns(true, f.callerA), "any-turn-token"}} {
		code, refused, text := callTool(t, h.endpoint, h.token, "list_skills", map[string]any{})
		if code != http.StatusOK || refused || !strings.Contains(text, "alice-private") || strings.Contains(text, "bob-private") {
			t.Errorf("%s: list_skills = %d %v %q", h.name, code, refused, text)
		}
		code, refused, text = callTool(t, h.endpoint, h.token, "read_skill", map[string]any{"name": "alice-private"})
		if code != http.StatusOK || refused || !strings.Contains(text, "the body of alice-private") {
			t.Errorf("%s: read_skill = %d %v %q", h.name, code, refused, text)
		}
		code, refused, text = callTool(t, h.endpoint, h.token, "read_skill", map[string]any{"name": "bob-private"})
		if !refused || !strings.Contains(text, string(apierr.CodeSkillNotFound)) && !strings.Contains(text, "not found") {
			t.Errorf("%s: another person's skill = %d %v %q", h.name, code, refused, text)
		}
	}
	code, refused, text := callTool(t, f.endpoint, tokenB, "read_skill", map[string]any{"name": "alice-private"})
	if code != http.StatusOK || !refused || strings.Contains(text, "the body of") {
		t.Errorf("bob's token reading alice's skill = %d %v %q", code, refused, text)
	}
}
