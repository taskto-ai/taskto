package mcpserver

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/agentpolicy/policytest"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
)

const (
	tokenOldGrant   = auth.AccessTokenPrefix + "fake-token-of-alice-old-grant"
	tokenAllButOne  = auth.AccessTokenPrefix + "fake-token-of-alice-without-skills"
	tokenSkillsOnly = auth.AccessTokenPrefix + "fake-token-of-alice-with-skills"
	tokenSkillsTwo  = auth.AccessTokenPrefix + "fake-token-of-alice-with-skills-too"
	grantBefore     = `{"host":"client.example","open":"ask","change":true,"files":true,"routines":true,"shared":true}`
	grantSkills     = `{"host":"","open":"blocked","change":false,"files":false,"routines":false,"shared":false,"skills":true}`
)

func (f *fixture) assistantToken(t *testing.T, raw, grant string) {
	t.Helper()
	sum := sha256.Sum256([]byte(raw))
	if _, err := f.db.Exec(`INSERT INTO access_tokens (user_id, workspace_id, name, token_hash, read_conversations, assistant) VALUES (?, ?, ?, ?, 1, ?)`,
		f.userA, f.wsA, raw, hex.EncodeToString(sum[:]), grant); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) skill(t *testing.T, workspace, user, space int64, name string) {
	t.Helper()
	scope, owner, in, generation := "user", any(user), any(nil), any(nil)
	if space != 0 {
		var g int64
		if err := f.db.QueryRow(`SELECT generation FROM spaces WHERE id = ?`, space).Scan(&g); err != nil {
			t.Fatal(err)
		}
		scope, owner, in, generation = "space", nil, space, g
	}
	if _, err := f.db.Exec(`INSERT INTO skills (workspace_id, scope, user_id, space_id, space_generation, name, title, description, body, created_by)
		VALUES (?, ?, ?, ?, ?, ?, 'Title', 'when to use it', ?, ?)`, workspace, scope, owner, in, generation, name, "the body of "+name, user); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) storedGrant(t *testing.T, raw string) (grant, revision string) {
	t.Helper()
	if err := f.db.QueryRow(`SELECT assistant, scope_revision FROM access_tokens WHERE name = ?`, raw).Scan(&grant, &revision); err != nil {
		t.Fatal(err)
	}
	return grant, revision
}

func TestAGrantStoredBeforeANewSwitchKeepsWorkingWithItsBytesUnchanged(t *testing.T) {
	f := newFixture(t)
	f.skill(t, f.wsA, f.userA, 0, "alice-private")
	f.assistantToken(t, tokenOldGrant, grantBefore)
	_, revision := f.storedGrant(t, tokenOldGrant)

	if code, refused, text := callTool(t, f.endpoint, tokenOldGrant, "list_docs", map[string]any{"space_id": f.spaceA}); code != http.StatusOK || refused {
		t.Fatalf("list_docs with a grant stored before the switch = %d %v %q", code, refused, text)
	}
	offered := names(listTools(t, f.endpoint, tokenOldGrant))
	for _, name := range []string{"open_conversation", "send_message", "list_docs", "list_routines", "list_shared_conversations"} {
		if !slices.Contains(offered, name) {
			t.Errorf("a grant stored before the switch lost %s: %v", name, offered)
		}
	}
	f.checkNoSkills(t, tokenOldGrant)
	if grant, after := f.storedGrant(t, tokenOldGrant); grant != grantBefore || after != revision {
		t.Fatalf("the stored grant changed by being used: %s (revision changed: %v)", grant, after != revision)
	}
}

func (f *fixture) checkNoSkills(t *testing.T, raw string) {
	t.Helper()
	offered := names(listTools(t, f.endpoint, raw))
	for name, args := range map[string]map[string]any{"list_skills": {}, "read_skill": {"name": "alice-private"}} {
		if slices.Contains(offered, name) {
			t.Errorf("%s is offered with the skills switch off", name)
		}
		if _, refused, text := callTool(t, f.endpoint, raw, name, args); !refused && !strings.Contains(text, "unknown tool") || strings.Contains(text, "alice-private") {
			t.Errorf("%s with the skills switch off = %v %q", name, refused, text)
		}
	}
}

func TestEveryOtherSwitchDoesNotGiveAnAssistantTheSkillsTools(t *testing.T) {
	f := newFixture(t)
	f.skill(t, f.wsA, f.userA, 0, "alice-private")
	f.assistantToken(t, tokenAllButOne, strings.Replace(grantBefore, "client.example", "", 1))
	f.checkNoSkills(t, tokenAllButOne)
}

func TestTheSkillsSwitchGivesAnAssistantTheOwnersSkillsAndNothingElse(t *testing.T) {
	f := newFixture(t)
	denied, open := f.deniedSpace(t)
	f.skill(t, f.wsA, f.userA, 0, "alice-private")
	f.skill(t, f.wsA, f.userA, denied, "denied-notes")
	f.skill(t, f.wsA, f.userA, open, "open-notes")
	var carol int64
	if err := f.db.QueryRow(`INSERT INTO users (email, name, password_hash) VALUES ('carol@example.com', 'Carol', 'x') RETURNING id`).Scan(&carol); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, f.wsA, carol); err != nil {
		t.Fatal(err)
	}
	f.skill(t, f.wsA, carol, 0, "carol-private")
	f.assistantToken(t, tokenSkillsOnly, grantSkills)

	offered := names(listTools(t, f.endpoint, tokenSkillsOnly))
	for _, name := range []string{"list_skills", "read_skill"} {
		if !slices.Contains(offered, name) {
			t.Fatalf("%s is not offered with the skills switch on: %v", name, offered)
		}
	}
	for _, name := range []string{"list_docs", "open_conversation", "send_message", "list_routines", "list_shared_conversations"} {
		if slices.Contains(offered, name) {
			t.Errorf("the skills switch also gives %s", name)
		}
	}
	_, refused, text := callTool(t, f.endpoint, tokenSkillsOnly, "list_skills", map[string]any{})
	if refused || !strings.Contains(text, "alice-private") || !strings.Contains(text, "open-notes") {
		t.Fatalf("list_skills = %v %q", refused, text)
	}
	if strings.Contains(text, "denied-notes") || strings.Contains(text, "carol-private") {
		t.Fatalf("list_skills gave a skill the owner's agents may not use: %q", text)
	}
	read := func(name string) (bool, string) {
		_, refused, text := callTool(t, f.endpoint, tokenSkillsOnly, "read_skill", map[string]any{"name": name})
		return refused, text
	}
	for _, name := range []string{"alice-private", "open-notes"} {
		if refused, text := read(name); refused || !strings.Contains(text, "the body of "+name) {
			t.Errorf("read_skill %s = %v %q", name, refused, text)
		}
	}
	missing := func(name string) {
		t.Helper()
		if refused, text := read(name); !refused || !strings.Contains(text, string(apierr.CodeSkillNotFound)) || strings.Contains(text, "the body of") {
			t.Errorf("read_skill %s = %v %q, want it not found", name, refused, text)
		}
	}
	missing("denied-notes")
	missing("carol-private")
	if _, err := f.db.Exec(`DELETE FROM space_members WHERE space_id = ? AND user_id = ?`, open, f.userA); err != nil {
		t.Fatal(err)
	}
	missing("open-notes")
}

func TestAPolicyThatDeniesReadsTakesTheSkillsToolsFromAnAssistant(t *testing.T) {
	f := newFixture(t)
	f.skill(t, f.wsA, f.userA, 0, "alice-private")
	f.assistantToken(t, tokenSkillsOnly, grantSkills)
	if _, err := f.db.Exec(`UPDATE memberships SET role = 'admin' WHERE workspace_id = ? AND user_id = ?`, f.wsA, f.userA); err != nil {
		t.Fatal(err)
	}
	policytest.Put(t, f.policy, f.wsA, f.userA, []string{"read"}, "owner_may")
	f.checkNoSkills(t, tokenSkillsOnly)
}

func TestAnAssistantsSkillCallsAreLimitedPerToken(t *testing.T) {
	f := newFixture(t)
	f.skill(t, f.wsA, f.userA, 0, "alice-private")
	f.assistantToken(t, tokenSkillsOnly, grantSkills)
	f.assistantToken(t, tokenSkillsTwo, grantSkills)
	call := func(raw string, i int) (bool, string) {
		name, args := "list_skills", map[string]any{}
		if i%2 == 1 {
			name, args = "read_skill", map[string]any{"name": "alice-private"}
		}
		_, refused, text := callTool(t, f.endpoint, raw, name, args)
		return refused, text
	}
	for i := range 60 {
		if refused, text := call(tokenSkillsOnly, i); refused {
			t.Fatalf("call %d of the minute was refused: %q", i+1, text)
		}
	}
	for i := range 2 {
		refused, text := call(tokenSkillsOnly, i)
		var seconds int
		if _, after, ok := strings.Cut(text, "try again in "); !refused || !ok {
			t.Fatalf("a call past the limit = %v %q", refused, text)
		} else if _, err := fmt.Sscan(after, &seconds); err != nil || seconds < 1 || seconds > 60 {
			t.Fatalf("the refusal gives no seconds to wait: %q", text)
		}
	}
	if refused, text := call(tokenSkillsTwo, 0); refused {
		t.Fatalf("another token shares the limit: %q", text)
	}
	if refused, text := call(tokenA, 0); refused {
		t.Fatalf("a general token is limited as an assistant: %q", text)
	}
}
