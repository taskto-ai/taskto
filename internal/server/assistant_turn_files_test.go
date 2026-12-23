package server

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/apierr"
)

var turnFileTools = []string{"list_spaces", "list_docs", "read_doc", "doc_history", "search_docs"}

func (s *stack) turnWith(rt *assistantRuntime, grant map[string]any) (int64, int64, string) {
	s.t.Helper()
	raw, made := s.assistantToken(s.alice.cookie, grant)
	conv := id(s.toolOK(raw, "open_conversation", map[string]any{"prompt": "start"})["conversation_id"])
	return conv, id(made["id"]), rt.inputs[len(rt.inputs)-1].Capability
}

func (s *stack) turnReads(capability, name string, args map[string]any, want string) {
	s.t.Helper()
	if code, out := s.turnTool(capability, name, args); code != 200 || !strings.Contains(out, want) {
		s.t.Fatalf("%s(%v) = %d %s, want %q", name, args, code, out, want)
	}
}

func (s *stack) turnRefused(capability, name string, args map[string]any, status int) string {
	s.t.Helper()
	code, out := s.turnTool(capability, name, args)
	if code != status {
		s.t.Fatalf("%s(%v) = %d %s, want %d", name, args, code, out, status)
	}
	return out
}

func TestTurnFilesNeedsFilesWhenSavedAndWhenUsed(t *testing.T) {
	s, rt := assistantStack(t)
	base := fmt.Sprintf("/api/workspaces/%d/tokens", s.one)
	bad := map[string]any{"open": "automatic", "turn_files": true}
	if code, _ := s.browser(s.alice.cookie, "POST", base, map[string]any{"name": "reader", "assistant": bad}); code != 400 || s.scalar("SELECT count(*) FROM access_tokens") != 0 {
		t.Fatalf("turn_files without files = %d", code)
	}
	raw, made := s.assistantToken(s.alice.cookie, map[string]any{"questions": false})
	patch := map[string]any{"read_conversations": false, "scope_revision": made["scope_revision"], "assistant": bad}
	if code, _ := s.browser(s.alice.cookie, "PATCH", fmt.Sprintf("%s/%d", base, id(made["id"])), patch); code != 400 {
		t.Fatalf("turn_files without files = %d", code)
	}
	if s.scalar("SELECT count(*) FROM access_tokens WHERE json_type(assistant,'$.turn_files') IS NOT NULL") != 0 {
		t.Fatal("a refused switch was stored")
	}

	s.put(s.alice.cookie, s.one, s.alice.private, "plan.md", "# Plan\n\nneedle\n")
	s.exec("UPDATE access_tokens SET assistant=json_set(assistant,'$.turn_files',json('true')) WHERE id=?", id(made["id"]))
	s.toolOK(raw, "open_conversation", map[string]any{"prompt": "start"})
	if in := rt.inputs[0]; in.Capability != "" || in.OfferedTools == nil || len(in.OfferedTools) != 0 {
		t.Fatalf("a stored switch without files offered %+v", in)
	}
	_, token, capability := s.turnWith(rt, map[string]any{"files": true, "turn_files": true})
	s.exec("UPDATE access_tokens SET assistant=json_set(assistant,'$.files',json('false')) WHERE id=?", token)
	for _, name := range turnFileTools {
		s.turnRefused(capability, name, map[string]any{"space_id": s.alice.private, "path": "plan.md", "query": "needle"}, 404)
	}
}

func TestATurnReadsWhatItsTokenMayReadAndNoOther(t *testing.T) {
	s, rt := assistantStack(t)
	s.put(s.alice.cookie, s.one, s.alice.private, "plan.md", "# Plan\n\nneedle\n")
	s.put(s.alice.cookie, s.one, s.alice.private, "secret.md", "# Hidden from agents\n")
	s.put(s.carol.cookie, s.one, s.carol.private, "plan.md", "# Carol's\n\nneedle\n")
	s.put(s.carol.cookie, s.one, s.secret, "plan.md", "# The secret space\n\nneedle\n")
	s.put(s.alice.cookie, s.two, s.alicePrivate2, "plan.md", "# The other workspace\n\nneedle\n")
	if code, body := s.mark(s.alice.cookie, s.alice.private, "secret.md", false); code >= 300 {
		t.Fatal(code, body)
	}
	_, _, capability := s.turnWith(rt, map[string]any{"files": true, "turn_files": true, "questions": false})
	if in := rt.inputs[0]; !slices.Equal(in.OfferedTools, turnFileTools) || in.Skills != "" {
		t.Fatalf("%+v", in)
	}

	mine := map[string]any{"space_id": s.alice.private, "path": "plan.md"}
	s.turnReads(capability, "read_doc", mine, "needle")
	s.turnReads(capability, "doc_history", mine, "version")
	s.turnReads(capability, "list_docs", map[string]any{"space_id": s.alice.private}, "plan.md")
	if n := s.scalar("SELECT count FROM agent_activity_daily WHERE kind='tool' AND name='read_doc' AND user_id=?", s.alice.id); n != 1 {
		t.Fatalf("one read was counted %d times", n)
	}
	code, spaces := s.turnTool(capability, "list_spaces", map[string]any{})
	if code != 200 || strings.Contains(spaces, "Secret") || strings.Contains(spaces, fmt.Sprintf(`"id":%d,`, s.carol.private)) || strings.Contains(spaces, fmt.Sprintf(`"id":%d,`, s.alicePrivate2)) {
		t.Fatal(code, spaces)
	}

	missing := s.turnRefused(capability, "read_doc", map[string]any{"space_id": 999999, "path": "plan.md"}, 404)
	for why, space := range map[string]int64{"another member's space": s.carol.private, "a shared space the owner is not in": s.secret, "another workspace": s.alicePrivate2} {
		for _, name := range []string{"read_doc", "doc_history"} {
			if out := s.turnRefused(capability, name, map[string]any{"space_id": space, "path": "plan.md"}, 404); out != missing {
				t.Errorf("%s is told from a missing space: %s", why, out)
			}
		}
		s.turnRefused(capability, "list_docs", map[string]any{"space_id": space}, 404)
		if code, out := s.turnTool(capability, "search_docs", map[string]any{"space_id": space, "query": "needle"}); code == 200 || strings.Contains(out, "plan.md") {
			t.Errorf("search in %s = %d %s", why, code, out)
		}
	}
	hidden := s.turnRefused(capability, "read_doc", map[string]any{"space_id": s.alice.private, "path": "secret.md"}, 404)
	if absent := s.turnRefused(capability, "read_doc", map[string]any{"space_id": s.alice.private, "path": "absent.md"}, 404); strings.ReplaceAll(hidden, "secret.md", "absent.md") != absent {
		t.Fatalf("a private path answers %s, a missing one %s", hidden, absent)
	}
}

func TestATurnThatReadsChangesNothing(t *testing.T) {
	s, rt := assistantStack(t)
	s.put(s.alice.cookie, s.one, s.alice.private, "plan.md", "# Plan\n")
	_, _, capability := s.turnWith(rt, map[string]any{"files": true, "turn_files": true, "skills": true, "routines": true, "shared": true})
	allowed := append([]string{"ask_question", "list_skills", "read_skill"}, turnFileTools...)
	tried := 0
	for _, d := range agenttools.Definitions() {
		if slices.Contains(allowed, d.Name) {
			continue
		}
		tried++
		s.turnRefused(capability, d.Name, map[string]any{"space_id": s.alice.private, "path": "plan.md", "content": "changed", "base_version": ""}, 404)
	}
	if tried < 40 {
		t.Fatalf("only %d tools were tried", tried)
	}
	s.turnReads(capability, "read_doc", map[string]any{"space_id": s.alice.private, "path": "plan.md"}, "# Plan")
	if n := s.scalar("SELECT coalesce(sum(count),0) FROM agent_activity_daily WHERE kind='tool' AND name NOT IN ('open_conversation','read_doc')"); n != 0 {
		t.Fatalf("%d refused calls ran", n)
	}
}

func TestLosingASpaceMidTurnRefusesTheNextRead(t *testing.T) {
	s, rt := assistantStack(t)
	s.put(s.alice.cookie, s.one, s.team, "plan.md", "# Team plan\n")
	_, token, capability := s.turnWith(rt, map[string]any{"files": true, "turn_files": true})
	args := map[string]any{"space_id": s.team, "path": "plan.md"}
	s.turnReads(capability, "read_doc", args, "Team plan")
	s.exec("DELETE FROM space_members WHERE space_id=? AND user_id=?", s.team, s.alice.id)
	s.turnRefused(capability, "read_doc", args, 404)
	s.turnRefused(capability, "list_docs", map[string]any{"space_id": s.team}, 404)

	s.put(s.alice.cookie, s.one, s.alice.private, "plan.md", "# Plan\n")
	mine := map[string]any{"space_id": s.alice.private, "path": "plan.md"}
	s.turnReads(capability, "read_doc", mine, "Plan")
	s.exec("UPDATE access_tokens SET scope_revision='changed' WHERE id=?", token)
	s.turnRefused(capability, "read_doc", mine, 404)
}

func TestAReadIsWithheldWhenTheGrantChangesWhileItRuns(t *testing.T) {
	s, rt := assistantStack(t)
	s.put(s.alice.cookie, s.one, s.alice.private, "plan.md", "# Plan\n")
	_, _, capability := s.turnWith(rt, map[string]any{"files": true, "turn_files": true})
	s.exec("CREATE TRIGGER change_grant AFTER INSERT ON agent_activity_daily WHEN NEW.name='read_doc' BEGIN UPDATE access_tokens SET scope_revision='changed'; END")
	if out := s.turnRefused(capability, "read_doc", map[string]any{"space_id": s.alice.private, "path": "plan.md"}, 404); strings.Contains(out, "# Plan") {
		t.Fatal(out)
	}
	if s.scalar("SELECT count(*) FROM access_tokens WHERE scope_revision='changed'") == 0 {
		t.Fatal("the grant did not change during the read")
	}
}

func TestATurnsReadsKeepToTheAgentPolicy(t *testing.T) {
	s, rt := assistantStack(t)
	s.put(s.alice.cookie, s.one, s.team, "plan.md", "# Team plan\n")
	grant := map[string]any{"files": true, "turn_files": true, "skills": true}
	_, _, capability := s.turnWith(rt, grant)
	args := map[string]any{"space_id": s.team, "path": "plan.md"}
	policy := func(version int, change func(map[string]any), name string, want apierr.Code) {
		t.Helper()
		s.agentPolicyWith(version, change)
		if out := s.turnRefused(capability, name, args, 403); !strings.Contains(out, string(want)) {
			t.Fatalf("%s: %s", name, out)
		}
	}
	generation := s.scalar("SELECT generation FROM spaces WHERE id=?", s.team)
	policy(0, func(b map[string]any) {
		b["denied_spaces"] = []map[string]any{{"id": s.team, "generation": generation}}
	}, "read_doc", apierr.CodeAgentSpaceDenied)
	policy(1, func(b map[string]any) { b["approval_classes"] = []string{"external"} }, "search_docs", apierr.CodeAgentApprovalUnavailable)
	policy(2, func(b map[string]any) { b["denied_classes"] = []string{"read"} }, "read_doc", apierr.CodeAgentToolDenied)
	s.turnWith(rt, grant)
	if in := rt.inputs[1]; !slices.Equal(in.OfferedTools, []string{"ask_question", "search_docs"}) || in.Skills != "" {
		t.Fatalf("a denied class was offered: %+v", in)
	}
}

func TestATurnReadsSkillsOnlyWithBothSwitches(t *testing.T) {
	s, rt := assistantStack(t)
	add := func(owner int64, name string) {
		s.exec(`INSERT INTO skills (workspace_id,scope,user_id,name,title,description,body,created_by) VALUES(?,'user',?,?,'Title','when to use it',?,?)`, s.one, owner, name, "the body of "+name, owner)
	}
	add(s.alice.id, "alice-skill")
	add(s.carol.id, "carol-skill")
	for name, grant := range map[string]map[string]any{
		"skills alone":     {"skills": true},
		"skills and files": {"skills": true, "files": true},
		"turn files alone": {"files": true, "turn_files": true},
	} {
		_, _, capability := s.turnWith(rt, grant)
		if in := rt.inputs[len(rt.inputs)-1]; in.Skills != "" || slices.Contains(in.OfferedTools, "read_skill") {
			t.Fatalf("%s offered skills: %+v", name, in)
		}
		s.turnRefused(capability, "list_skills", map[string]any{}, 404)
		s.turnRefused(capability, "read_skill", map[string]any{"name": "alice-skill"}, 404)
	}
	_, _, capability := s.turnWith(rt, map[string]any{"skills": true, "files": true, "turn_files": true})
	in := rt.inputs[len(rt.inputs)-1]
	if !strings.Contains(in.Skills, "alice-skill") || strings.Contains(in.Skills, "carol-skill") || !slices.Contains(in.OfferedTools, "read_skill") || !slices.Contains(in.OfferedTools, "list_skills") {
		t.Fatalf("%+v", in)
	}
	s.turnReads(capability, "read_skill", map[string]any{"name": "alice-skill"}, "the body of alice-skill")
	if code, out := s.turnTool(capability, "list_skills", map[string]any{}); code != http.StatusOK || strings.Contains(out, "carol-skill") {
		t.Fatal(code, out)
	}
	theirs := s.turnRefused(capability, "read_skill", map[string]any{"name": "carol-skill"}, 404)
	if absent := s.turnRefused(capability, "read_skill", map[string]any{"name": "no-such-skill"}, 404); theirs != absent {
		t.Fatalf("another member's skill answers %s, a missing one %s", theirs, absent)
	}
}

func TestATurnGetsAnImageAsThePictureItself(t *testing.T) {
	s, rt := assistantStack(t)
	var picture bytes.Buffer
	if err := png.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 4, 4))); err != nil {
		t.Fatal(err)
	}
	s.putFile(s.alice.cookie, s.one, s.alice.private, "diagram.png", picture.Bytes())
	_, _, capability := s.turnWith(rt, map[string]any{"files": true, "turn_files": true})
	r := httptest.NewRequest(http.MethodPost, "/tools/read_doc", strings.NewReader(fmt.Sprintf(`{"space_id":%d,"path":"diagram.png"}`, s.alice.private)))
	r.Header.Set("Authorization", "Bearer "+capability)
	rec := httptest.NewRecorder()
	s.tools.ServeHTTP(rec, r)
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != agenttools.ImageReplyType {
		t.Fatalf("%d %s %.200s", rec.Code, rec.Header().Get("Content-Type"), rec.Body)
	}
}
