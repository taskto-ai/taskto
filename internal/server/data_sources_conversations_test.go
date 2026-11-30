package server

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"taskto.ai/taskto/internal/apps"
	"taskto.ai/taskto/internal/conversations"
)

func TestAnApprovedConversationsSlotAnswersWithTheViewersOwnOnTheHTTPRoutes(t *testing.T) {
	s := newStackDB(t, func(o *Options, sqlDB *sql.DB) {
		o.Conversations = conversations.New(sqlDB, nil)
	})
	for i, owner := range []int64{s.alice.id, s.bob.id, s.bob.id} {
		title := []string{"alice only", "bob first", "bob second"}[i]
		if _, err := s.db.Exec(`INSERT INTO conversations (workspace_id, owner_id, agent_id, title, usage_mark) VALUES (?, ?, ?, ?, 0)`, s.one, owner, 500+i, title); err != nil {
			t.Fatal(err)
		}
	}

	ex, err := apps.Examples()
	if err != nil {
		t.Fatal(err)
	}
	def := ex[0].Definition
	def.DataSources = map[string]apps.DataSourceSlot{"work": {Kind: "conversations", Read: []string{"recent", "count_open"}}}
	base := s.apps(s.one, s.team)
	code, created := s.browser(s.bob.cookie, http.MethodPost, base, map[string]any{"name": "Work", "definition": def})
	if code != http.StatusCreated {
		t.Fatalf("create app = %d %v", code, created)
	}
	app := fmt.Sprintf("%s/%d", base, id(created["id"]))
	_, status := s.browser(s.bob.cookie, http.MethodGet, app+"/data-sources", nil)
	hash := status["slots"].([]any)[0].(map[string]any)["contract_hash"]
	code, request := s.browser(s.bob.cookie, http.MethodPost, app+"/data-sources/work/request", map[string]any{"contract_hash": hash})
	if code != http.StatusOK {
		t.Fatalf("request = %d %v", code, request)
	}
	approve := fmt.Sprintf("/api/workspaces/%d/data-source-approvals/%d/approve", s.one, id(request["id"]))
	if code, body := s.browser(s.alice.cookie, http.MethodPost, approve, map[string]any{}); code != http.StatusOK {
		t.Fatalf("approve = %d %v", code, body)
	}
	if code, body := s.browser(s.bob.cookie, http.MethodPost, app+"/publish", map[string]any{"version": id(created["version"]), "acknowledge": []any{}}); code != http.StatusOK {
		t.Fatalf("publish = %d %v", code, body)
	}

	rec := s.request(http.MethodGet, app+"/data-sources/values", nil, sameOrigin(s.bob.cookie))
	if rec.Code != http.StatusOK {
		t.Fatalf("values = %d %s", rec.Code, rec.Body)
	}
	var msgs []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &msgs); err != nil {
		t.Fatal(err)
	}
	var slot map[string]any
	for _, m := range msgs {
		if upd, ok := m["updateDataModel"].(map[string]any); ok && upd["path"] == "/"+apps.SourcesKey {
			slot, _ = upd["value"].(map[string]any)["work"].(map[string]any)
		}
	}
	if slot == nil || slot["_unavailable"] != nil {
		t.Fatalf("the slot = %v, want bob's own conversations", slot)
	}
	titles := []string{}
	for _, item := range slot["recent"].([]any) {
		titles = append(titles, item.(map[string]any)["title"].(string))
	}
	slices.Sort(titles)
	if !slices.Equal(titles, []string{"bob first", "bob second"}) || slot["count_open"] != 2.0 {
		t.Fatalf("bob sees %v and %v open", titles, slot["count_open"])
	}
}
