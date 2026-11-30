package server

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/apps"
	"taskto.ai/taskto/internal/quota"
)

func TestAnApprovedStorageSlotAnswersWithTheViewersOwnUsageOnTheHTTPRoutes(t *testing.T) {
	var q *quota.Service
	s := newStackDB(t, func(o *Options, sqlDB *sql.DB) {
		q = quota.New(sqlDB, quota.Limits{User: 1 << 20}, o.Search.Knowledge())
		o.Search.Knowledge().SetQuota(q.KnowledgeCheck())
		o.Quota = q
	})
	if code, body := s.putClip(s.bob.cookie, s.one, s.bob.private, "a.mp4", 60<<10); code != http.StatusCreated {
		t.Fatalf("bob's clip = %d %v", code, body)
	}

	ex, err := apps.Examples()
	if err != nil {
		t.Fatal(err)
	}
	def := ex[0].Definition
	def.DataSources = map[string]apps.DataSourceSlot{"usage": {Kind: "storage_usage", Read: []string{"used_bytes", "quota_bytes"}}}
	base := s.apps(s.one, s.team)
	code, created := s.browser(s.bob.cookie, http.MethodPost, base, map[string]any{"name": "Usage", "definition": def})
	if code != http.StatusCreated {
		t.Fatalf("create app = %d %v", code, created)
	}
	appID := id(created["id"])
	app := fmt.Sprintf("%s/%d", base, appID)

	code, status := s.browser(s.bob.cookie, http.MethodGet, app+"/data-sources", nil)
	slots, _ := status["slots"].([]any)
	if code != http.StatusOK || len(slots) != 1 {
		t.Fatalf("data sources = %d %v", code, status)
	}
	hash := slots[0].(map[string]any)["contract_hash"]
	code, request := s.browser(s.bob.cookie, http.MethodPost, app+"/data-sources/usage/request", map[string]any{"contract_hash": hash})
	if code != http.StatusOK {
		t.Fatalf("request = %d %v", code, request)
	}
	approvals := fmt.Sprintf("/api/workspaces/%d/data-source-approvals/%d/approve", s.one, id(request["id"]))
	if code, body := s.browser(s.alice.cookie, http.MethodPost, approvals, map[string]any{}); code != http.StatusOK {
		t.Fatalf("approve = %d %v", code, body)
	}

	if code, body := s.browser(s.bob.cookie, http.MethodPost, app+"/publish", map[string]any{"version": id(created["version"]), "acknowledge": []any{}}); code != http.StatusOK {
		t.Fatalf("publish = %d %v", code, body)
	}

	mine, found, err := q.Mine(t.Context(), s.one, s.bob.id)
	if err != nil || !found || mine.Total == 0 {
		t.Fatalf("bob's usage = %+v %v %v", mine, found, err)
	}

	rec := s.request(http.MethodGet, app+"/data-sources/values", nil, sameOrigin(s.bob.cookie))
	if rec.Code != http.StatusOK {
		t.Fatalf("values = %d %s", rec.Code, rec.Body)
	}
	var msgs []map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &msgs); err != nil {
		t.Fatal(err)
	}
	var usage map[string]any
	for _, m := range msgs {
		if upd, ok := m["updateDataModel"].(map[string]any); ok && upd["path"] == "/"+apps.SourcesKey {
			usage, _ = upd["value"].(map[string]any)["usage"].(map[string]any)
		}
	}
	if usage == nil || usage["_unavailable"] != nil {
		t.Fatalf("the slot = %v, want bob's own usage", usage)
	}
	if usage["used_bytes"] != float64(mine.Total) || usage["quota_bytes"] != float64(1<<20) {
		t.Fatalf("the slot = %v, want used_bytes %d and quota_bytes %d", usage, mine.Total, 1<<20)
	}
}
