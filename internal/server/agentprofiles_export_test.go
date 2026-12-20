package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/agentprofiles"
)

func checkAgentExport(t *testing.T, files map[string][]byte, want map[string]string, excluded ...string) {
	t.Helper()
	var manifest struct {
		Counts map[string]int `json:"counts"`
	}
	if err := json.Unmarshal(files["manifest.json"], &manifest); err != nil || manifest.Counts["agents"] != len(want) {
		t.Fatalf("manifest: %v, %v", manifest, err)
	}
	found := 0
	for file, data := range files {
		for _, needle := range excluded {
			if bytes.Contains(data, []byte(needle)) {
				t.Errorf("%q in %s", needle, file)
			}
		}
		if !strings.HasSuffix(file, "agents.json") {
			continue
		}
		var list agentprofiles.ProfileList
		if err := json.Unmarshal(data, &list); err != nil {
			t.Fatal(err)
		}
		if len(list.Agents) != 1 || list.Agents[0].Instructions != want[file] {
			t.Fatalf("%s: %s", file, data)
		}
		found++
	}
	if found != len(want) {
		t.Fatalf("archive: %v", names(files))
	}
}

func TestAgentProfileExportsSeparatePeopleSharedChatsAndWorkspaces(t *testing.T) {
	s := exportStack(t, map[int64][]string{12: {"Visible message"}}, nil)
	mine := s.saveAgent(s.bob.cookie, personalAgents(s.one), agentDraft("sales-assistant"))
	s.saveAgent(s.alice.cookie, personalAgents(s.one), agentDraft("admin-private"))
	s.saveAgent(s.bob.cookie, teamAgents(s.one, s.team), agentDraft("team-agent"))
	s.saveAgent(s.carol.cookie, teamAgents(s.one, s.secret), agentDraft("hidden-agent"))
	s.saveAgent(s.alice.cookie, companyAgents(s.one), agentDraft("company-agent"))
	s.saveAgent(s.alice.cookie, companyAgents(s.two), agentDraft("elsewhere"))
	chat := s.conversation(s.one, s.bob.id, 12, "Shared")
	profile := s.scalar("SELECT id FROM agent_profiles WHERE user_id=?", s.bob.id)
	tx, err := s.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := agentprofiles.Capture(t.Context(), tx, s.one, s.bob.id, chat, profile); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	s.exec("INSERT INTO conversation_members(conversation_id,user_id,role) VALUES(?,?,'viewer')", chat, s.alice.id)
	if code, body := s.browser(s.bob.cookie, http.MethodPatch, mine, map[string]any{"instructions": "Edited starter", "enabled": false}); code != 200 {
		t.Fatalf("patch: %d %v", code, body)
	}
	checkAgentExport(t, unzip(t, s.export(s.bob.cookie, s.one)), map[string]string{"agents.json": "Edited starter"}, "admin-private", "team-agent", "hidden-agent", "company-agent", "elsewhere")
	checkAgentExport(t, unzip(t, s.export(s.alice.cookie, s.one)), map[string]string{"agents.json": "Private guidance for admin-private"}, "sales-assistant", "Edited starter", "Visible message", "elsewhere")
	checkAgentExport(t, unzip(t, s.workspaceExport(s.alice.cookie, s.one)), map[string]string{
		"agents.json": "Private guidance for company-agent",
		fmt.Sprintf("spaces/%d-Team/agents.json", s.team): "Private guidance for team-agent",
	}, "sales-assistant", "Edited starter", "admin-private", "hidden-agent", "elsewhere", "Visible message")
	checkAgentExport(t, unzip(t, s.workspaceExport(s.alice.cookie, s.two)), map[string]string{"agents.json": "Private guidance for elsewhere"}, "sales-assistant", "admin-private", "hidden-agent", "team-agent", "company-agent")
	if code, _ := s.browser(s.bob.cookie, http.MethodDelete, mine, nil); code != 204 {
		t.Fatal(code)
	}
	if s.scalar(`SELECT count(*) FROM conversation_agents WHERE conversation_id=? AND profile_id IS NULL AND instructions='Private guidance for sales-assistant'`, chat) != 1 {
		t.Fatal("profile removal changed a snapshot")
	}
}

func TestAgentProfileRemovalWithMembershipSpaceAndWorkspace(t *testing.T) {
	s := newStack(t)
	s.saveAgent(s.bob.cookie, personalAgents(s.one), agentDraft("personal"))
	s.saveAgent(s.bob.cookie, teamAgents(s.one, s.team), agentDraft("team"))
	s.saveAgent(s.alice.cookie, companyAgents(s.one), agentDraft("company"))
	s.saveAgent(s.alice.cookie, companyAgents(s.two), agentDraft("other"))
	if code, reply := s.browser(s.alice.cookie, http.MethodDelete, fmt.Sprintf("/api/workspaces/%d/members/%d", s.one, s.bob.id), nil); code != 204 {
		t.Fatalf("remove member: %d %v", code, reply)
	}
	if s.scalar("SELECT count(*) FROM agent_profiles WHERE scope='user'") != 0 || s.scalar("SELECT count(*) FROM agent_profiles WHERE space_id=?", s.team) != 1 {
		t.Fatal("membership cleanup crossed scopes")
	}
	s.exec("DELETE FROM spaces WHERE id=?", s.team)
	if s.scalar("SELECT count(*) FROM agent_profiles WHERE scope='space'") != 0 {
		t.Fatal("team profile survived")
	}
	s.exec("DELETE FROM workspaces WHERE id=?", s.two)
	if s.scalar("SELECT count(*) FROM agent_profiles") != 1 || s.scalar("SELECT count(*) FROM agent_profiles WHERE workspace_id=?", s.one) != 1 {
		t.Fatal("workspace cleanup crossed scopes")
	}
}
