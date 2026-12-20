package agenttools

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentpolicy/policytest"
	"taskto.ai/taskto/internal/skills"
)

func TestASkillOfADeniedSpaceIsNeitherListedNorReadByTheAgent(t *testing.T) {
	w := newWorld(t)
	w.skill(skills.ScopeUser, w.alice, w.one, 0, "alice-private")
	w.skill(skills.ScopeSpace, w.alice, w.one, w.shared, "team-notes")
	w.skill(skills.ScopeWorkspace, w.alice, w.one, 0, "house-style")
	w.skill(skills.ScopeUser, w.alice, w.two, 0, "alice-other-workspace")
	policytest.PutDeniedSpaces(t, w.db, w.policy(), w.one, w.alice, w.shared)

	for name, conv := range map[string]int64{"alice": w.aliceConv, "bob": w.bobConv} {
		got := skillNames(w.ok(conv, "list_skills", map[string]any{}))
		if slices.Contains(got, "team-notes") {
			t.Errorf("%s's agent lists a denied space's skill: %v", name, got)
		}
		w.status(http.StatusNotFound, conv, "read_skill", map[string]any{"name": "team-notes"})
		if !slices.Contains(got, "house-style") {
			t.Errorf("%s's agent lost the workspace's skill: %v", name, got)
		}
	}
	if got := skillNames(w.ok(w.aliceConv, "list_skills", map[string]any{})); !slices.Contains(got, "alice-private") {
		t.Errorf("alice's agent lost her own skill: %v", got)
	}
	if got := skillNames(w.ok(w.aliceConv2, "list_skills", map[string]any{})); strings.Join(got, ",") != "alice-other-workspace" {
		t.Errorf("the other workspace's skills = %v", got)
	}
	people, err := w.skills.ForUser(context.Background(), w.one, w.alice)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(skillSet(people), "team-notes") {
		t.Errorf("the person's own list lost the denied space's skill: %v", skillSet(people))
	}
	if got := policytest.AllDenials(t, w.db); got != 0 {
		t.Errorf("leaving skills out recorded %d refusals", got)
	}

	policytest.PutDeniedSpaces(t, w.db, w.policy(), w.one, w.alice)
	if got := skillNames(w.ok(w.aliceConv, "list_skills", map[string]any{})); !slices.Contains(got, "team-notes") {
		t.Errorf("the skill did not come back with the space: %v", got)
	}
	w.ok(w.aliceConv, "read_skill", map[string]any{"name": "team-notes"})
}

func TestSkillsAreRefusedWhenThePolicyCannotBeRead(t *testing.T) {
	w := newWorld(t)
	w.skill(skills.ScopeSpace, w.alice, w.one, w.shared, "team-notes")
	w.skills.WithPolicy(policytest.Failing{})
	defer w.skills.WithPolicy(agentpolicy.New(w.db))

	if code, out := w.call(w.aliceConv, "list_skills", map[string]any{}); code != http.StatusInternalServerError {
		t.Fatalf("list_skills with an unreadable policy = %d %v", code, out)
	}
	if code, out := w.call(w.aliceConv, "read_skill", map[string]any{"name": "team-notes"}); code != http.StatusInternalServerError {
		t.Fatalf("read_skill with an unreadable policy = %d %v", code, out)
	}
}

func skillSet(list []skills.Skill) []string {
	out := make([]string, 0, len(list))
	for _, s := range list {
		out = append(out, s.Name)
	}
	return out
}
