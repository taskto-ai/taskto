package agenttools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/skills"
)

func (w *world) skill(scope skills.Scope, actor, workspace, space int64, name string) {
	w.t.Helper()
	o := skills.Owner{Scope: scope, WorkspaceID: workspace, UserID: actor}
	if scope == skills.ScopeSpace {
		o.SpaceID = space
		o.SpaceGeneration = w.insert(`SELECT generation FROM spaces WHERE id = ?`, space)
	}
	_, err := w.skills.Create(context.Background(), o, actor, skills.Input{
		Name: name, Title: "Title of " + name, Description: "when to use " + name, Body: "the body of " + name,
	})
	if err != nil {
		w.t.Fatalf("create %s: %v", name, err)
	}
}

func skillNames(out map[string]any) []string {
	var names []string
	for _, s := range out["skills"].([]any) {
		names = append(names, s.(map[string]any)["name"].(string))
	}
	return names
}

func TestSkillToolsAreReadOnlyAndForEverySurface(t *testing.T) {
	found := 0
	for _, d := range Definitions() {
		if d.Name != "list_skills" && d.Name != "read_skill" {
			continue
		}
		found++
		if !d.ReadOnly || d.ConversationOnly || d.NoToken {
			t.Errorf("%s = %+v", d.Name, d)
		}
	}
	if found != 2 {
		t.Fatalf("%d skill tools defined", found)
	}
}

func TestListSkillsGivesTheOwnersSkillsAndNoOnesElse(t *testing.T) {
	w := newWorld(t)
	w.skill(skills.ScopeUser, w.alice, w.one, 0, "alice-private")
	w.skill(skills.ScopeUser, w.bob, w.one, 0, "bob-private")
	w.skill(skills.ScopeSpace, w.alice, w.one, w.shared, "team-notes")
	w.skill(skills.ScopeWorkspace, w.alice, w.one, 0, "house-style")
	w.skill(skills.ScopeUser, w.alice, w.two, 0, "alice-other-workspace")

	if got := skillNames(w.ok(w.aliceConv, "list_skills", map[string]any{})); strings.Join(got, ",") != "alice-private,team-notes,house-style" {
		t.Errorf("alice's skills = %v", got)
	}
	if got := skillNames(w.ok(w.bobConv, "list_skills", map[string]any{})); strings.Join(got, ",") != "bob-private,team-notes,house-style" {
		t.Errorf("bob's skills = %v", got)
	}
	if got := skillNames(w.ok(w.aliceConv2, "list_skills", map[string]any{})); strings.Join(got, ",") != "alice-other-workspace" {
		t.Errorf("alice's skills in the other workspace = %v", got)
	}
}

func TestReadSkillOfAnotherPersonsPersonalSkillIsNotFound(t *testing.T) {
	w := newWorld(t)
	w.skill(skills.ScopeUser, w.alice, w.one, 0, "alice-private")
	out := w.status(http.StatusNotFound, w.bobConv, "read_skill", map[string]any{"name": "alice-private"})
	if out["code"] != "skill_not_found" || strings.Contains(out["error"].(string), "the body") {
		t.Fatalf("reply = %v", out)
	}
	if got := w.ok(w.aliceConv, "read_skill", map[string]any{"name": "alice-private"}); got["body"] != "the body of alice-private" || got["scope"] != "user" {
		t.Fatalf("alice's own = %v", got)
	}
}

func TestReadSkillOfASpaceTheOwnerCannotReadIsNotFound(t *testing.T) {
	w := newWorld(t)
	closed := w.insert(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', 'Alice only') RETURNING id`, w.one)
	w.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, closed, w.alice)
	w.skill(skills.ScopeSpace, w.alice, w.one, closed, "closed-notes")
	w.status(http.StatusNotFound, w.bobConv, "read_skill", map[string]any{"name": "closed-notes"})
	if got := w.ok(w.aliceConv, "read_skill", map[string]any{"name": "closed-notes"}); got["space_id"] != float64(closed) {
		t.Fatalf("alice's = %v", got)
	}
}

func TestReadSkillOfAnotherWorkspaceIsNotFound(t *testing.T) {
	w := newWorld(t)
	w.skill(skills.ScopeWorkspace, w.alice, w.one, 0, "house-style")
	w.status(http.StatusNotFound, w.aliceConv2, "read_skill", map[string]any{"name": "house-style"})
}

func TestReadSkillFollowsAccessThatChangesAfterTheIndexWasMade(t *testing.T) {
	w := newWorld(t)
	w.skill(skills.ScopeSpace, w.alice, w.one, w.shared, "team-notes")
	w.ok(w.bobConv, "read_skill", map[string]any{"name": "team-notes"})
	w.exec(`DELETE FROM space_members WHERE space_id = ? AND user_id = ?`, w.shared, w.bob)
	w.status(http.StatusNotFound, w.bobConv, "read_skill", map[string]any{"name": "team-notes"})
}

func TestAMoreSpecificSkillIsTheOneReadAndADisabledOneIsNot(t *testing.T) {
	w := newWorld(t)
	w.skill(skills.ScopeWorkspace, w.alice, w.one, 0, "quote")
	w.skill(skills.ScopeUser, w.bob, w.one, 0, "quote")
	if got := w.ok(w.bobConv, "read_skill", map[string]any{"name": "quote"}); got["scope"] != "user" {
		t.Errorf("bob read %v", got)
	}
	if got := w.ok(w.aliceConv, "read_skill", map[string]any{"name": "quote"}); got["scope"] != "workspace" {
		t.Errorf("alice read %v", got)
	}
	w.exec(`UPDATE skills SET enabled = 0 WHERE scope = 'user'`)
	if got := w.ok(w.bobConv, "read_skill", map[string]any{"name": "quote"}); got["scope"] != "workspace" {
		t.Errorf("bob read %v after disabling his own", got)
	}
	w.exec(`UPDATE skills SET enabled = 0`)
	w.status(http.StatusNotFound, w.bobConv, "read_skill", map[string]any{"name": "quote"})
}

func TestListSkillsStopsAtTheLimitAndSaysHowManyWereLeftOut(t *testing.T) {
	w := newWorld(t)
	for i := range skills.MaxListed + 3 {
		w.exec(`INSERT INTO skills (workspace_id, scope, user_id, name, title, description, body, created_by) VALUES (?, 'user', ?, ?, 't', 'd', 'b', ?)`,
			w.one, w.alice, "skill-"+strings.Repeat("a", i/26)+string(rune('a'+i%26)), w.alice)
	}
	out := w.ok(w.aliceConv, "list_skills", map[string]any{})
	if n := len(skillNames(out)); n != skills.MaxListed || out["omitted"] != float64(3) {
		t.Fatalf("%d listed, omitted %v", n, out["omitted"])
	}
}

func TestSkillToolsRefuseWhatTheyDoNotTake(t *testing.T) {
	w := newWorld(t)
	w.status(http.StatusBadRequest, w.aliceConv, "list_skills", map[string]any{"scope": "user"})
	w.status(http.StatusBadRequest, w.aliceConv, "read_skill", map[string]any{"name": "a", "user_id": w.bob})
	w.status(http.StatusBadRequest, w.aliceConv, "read_skill", map[string]any{})
}

func (w *world) rawSkill(name, title, description, body string) {
	w.t.Helper()
	w.exec(`INSERT INTO skills (workspace_id, scope, user_id, name, title, description, body, created_by) VALUES (?, 'user', ?, ?, ?, ?, ?, ?)`,
		w.one, w.alice, name, title, description, body, w.alice)
}

func TestListSkillsStopsBeforeTheEncodedListPassesTheResultLimit(t *testing.T) {
	w := newWorld(t)
	for i := range skills.MaxListed {
		w.rawSkill(fmt.Sprintf("skill-%03d", i), strings.Repeat(`"`, skills.MaxTitle), strings.Repeat(`"`, skills.MaxDescription), "b")
	}
	code, raw := w.raw(w.aliceConv, "list_skills", map[string]any{})
	if code != http.StatusOK || len(raw) > MaxResult {
		t.Fatalf("list_skills = %d, %d bytes", code, len(raw))
	}
	var out struct {
		Skills  []struct{ Name string } `json:"skills"`
		Omitted int                     `json:"omitted"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Skills) == 0 || out.Omitted == 0 || len(out.Skills)+out.Omitted != skills.MaxListed {
		t.Fatalf("%d listed, omitted %d", len(out.Skills), out.Omitted)
	}
	for i, s := range out.Skills {
		if s.Name != fmt.Sprintf("skill-%03d", i) {
			t.Fatalf("entry %d is %q: the order changed", i, s.Name)
		}
	}
}

func TestListSkillsKeepsEveryEntryWhenAmpersandsFit(t *testing.T) {
	w := newWorld(t)
	for i := range skills.MaxListed {
		w.rawSkill(fmt.Sprintf("skill-%03d", i), "t", strings.Repeat("&", skills.MaxDescription), "b")
	}
	out := w.ok(w.aliceConv, "list_skills", map[string]any{})
	if n := len(skillNames(out)); n != skills.MaxListed || out["omitted"] != float64(0) {
		t.Fatalf("%d listed, omitted %v", n, out["omitted"])
	}
}

func TestReadSkillGivesABodyOfAmpersandsWithinTheLimit(t *testing.T) {
	w := newWorld(t)
	body := strings.Repeat("&<>", 4000)
	w.rawSkill("markup", "Markup", "when markup", body)
	if got := w.ok(w.aliceConv, "read_skill", map[string]any{"name": "markup"}); got["body"] != body {
		t.Fatalf("the body came back as %d bytes, want %d", len(fmt.Sprint(got["body"])), len(body))
	}
}

func (w *world) raw(conv int64, tool string, args any) (int, []byte) {
	w.t.Helper()
	body, err := json.Marshal(args)
	if err != nil {
		w.t.Fatal(err)
	}
	r := httptest.NewRequest(http.MethodPost, "/tools/"+tool, bytes.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+w.capability(conv))
	rec := httptest.NewRecorder()
	w.tools.ServeHTTP(rec, r)
	return rec.Code, rec.Body.Bytes()
}

func TestConversationSelectionMatchesPromptListAndDirectSkillReads(t *testing.T) {
	w := newWorld(t)
	w.skills.SetConversationSelection(conversations.New(w.db, nil).SelectedSkills)
	w.skill(skills.ScopeWorkspace, w.alice, w.one, 0, "quote")
	w.skill(skills.ScopeSpace, w.alice, w.one, w.shared, "team")
	w.skill(skills.ScopeUser, w.bob, w.one, 0, "personal")
	w.skill(skills.ScopeUser, w.alice, w.one, 0, "other")
	quote := w.insert("SELECT id FROM skills WHERE name='quote'")
	team := w.insert("SELECT id FROM skills WHERE name='team'")
	other := w.insert("SELECT id FROM skills WHERE name='other'")
	w.exec(`INSERT INTO conversation_agents(conversation_id,scope,name,title,instructions,skills_mode,skill_ids)
		VALUES (?,'user','writer','Writer','Voice','selected',json_array(?,?,?))`, w.bobConv, quote, team, other)
	check := func(want ...string) {
		t.Helper()
		index := w.skills.Index(t.Context(), w.one, w.bob, w.bobConv)
		got := skillNames(w.ok(w.bobConv, "list_skills", map[string]any{}))
		if !slices.Equal(got, want) {
			t.Fatalf("listed %v, want %v", got, want)
		}
		for _, name := range []string{"quote", "team", "personal", "other"} {
			has := slices.Contains(want, name)
			if strings.Contains(index, "- "+name+" (") != has {
				t.Fatalf("prompt %q, want %v", index, want)
			}
			status := http.StatusNotFound
			if has {
				status = http.StatusOK
			}
			w.status(status, w.bobConv, "read_skill", map[string]string{"name": name})
		}
	}
	check("team", "quote")
	w.exec("UPDATE skills SET body='Edited guidance' WHERE id=?", team)
	if got := w.ok(w.bobConv, "read_skill", map[string]string{"name": "team"}); got["body"] != "Edited guidance" {
		t.Fatal(got)
	}
	w.skill(skills.ScopeUser, w.bob, w.one, 0, "quote")
	check("team")
	w.exec("DELETE FROM skills WHERE name='quote' AND scope='user'")
	check("team", "quote")
	w.exec("UPDATE skills SET enabled=0 WHERE id=?", quote)
	check("team")
	w.exec("DELETE FROM skills WHERE id=?", quote)
	w.skill(skills.ScopeWorkspace, w.alice, w.one, 0, "quote")
	check("team")
	w.exec("DELETE FROM space_members WHERE user_id=? AND space_id=?", w.bob, w.shared)
	check()
	if got := skillNames(w.ok(w.aliceConv, "list_skills", map[string]any{})); !slices.Equal(got, []string{"other", "team", "quote"}) {
		t.Fatal(got)
	}
}

func TestEmptyAndAllSkillSelectionsWithoutKnowledge(t *testing.T) {
	w := newWorld(t)
	w.skills.SetConversationSelection(conversations.New(w.db, nil).SelectedSkills)
	w.skill(skills.ScopeWorkspace, w.alice, w.one, 0, "house-style")
	w.exec(`INSERT INTO conversation_agents(conversation_id,scope,name,title,instructions,skills_mode)
        VALUES (?,'user','sales-assistant','Sales assistant','Voice','selected'),(?,'workspace','sales-assistant','Sales assistant','Voice','all')`, w.aliceConv, w.bobConv)
	if got := skillNames(w.ok(w.aliceConv, "list_skills", map[string]any{})); len(got) != 0 || w.skills.Index(t.Context(), w.one, w.alice, w.aliceConv) != "" {
		t.Fatal(got)
	}
	w.status(404, w.aliceConv, "read_skill", map[string]string{"name": "house-style"})
	if got := skillNames(w.ok(w.bobConv, "list_skills", map[string]any{})); !slices.Equal(got, []string{"house-style"}) {
		t.Fatal(got)
	}
	w.ok(w.bobConv, "read_skill", map[string]string{"name": "house-style"})
	w.exec("INSERT INTO conversation_members(conversation_id,user_id,role) VALUES (?,?,'viewer')", w.bobConv, w.alice)
	if got := skillNames(w.ok(w.bobConv, "list_skills", map[string]any{})); len(got) != 0 || w.skills.Index(t.Context(), w.one, w.bob, w.bobConv) != "" {
		t.Fatal(got)
	}
	w.status(404, w.bobConv, "read_skill", map[string]string{"name": "house-style"})
	w.exec("DELETE FROM conversation_members WHERE conversation_id=?", w.bobConv)
	w.ok(w.bobConv, "read_skill", map[string]string{"name": "house-style"})
}

func TestViewerSuppressesStandardChatSkillReads(t *testing.T) {
	w := newWorld(t)
	w.skills.SetConversationSelection(conversations.New(w.db, nil).SelectedSkills)
	w.skill(skills.ScopeUser, w.bob, w.one, 0, "personal")
	w.ok(w.bobConv, "read_skill", map[string]string{"name": "personal"})
	w.exec("INSERT INTO conversation_members(conversation_id,user_id,role) VALUES (?,?,'viewer')", w.bobConv, w.alice)
	if names := skillNames(w.ok(w.bobConv, "list_skills", map[string]any{})); len(names) != 0 {
		t.Fatalf("viewer-only chat listed %v", names)
	}
	w.status(404, w.bobConv, "read_skill", map[string]string{"name": "personal"})
	w.exec("DELETE FROM conversation_members WHERE conversation_id=?", w.bobConv)
	w.ok(w.bobConv, "read_skill", map[string]string{"name": "personal"})
}
