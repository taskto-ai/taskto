package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/retention"
)

func lowerWithReceipts(t *testing.T, c *mountedClient, workspace int64, pairs ...string) {
	t.Helper()
	var list []map[string]any
	for i := 0; i+1 < len(pairs); i += 2 {
		list = append(list, map[string]any{"name": pairs[i], "value": pairs[i+1]})
	}
	path := fmt.Sprintf("/api/workspaces/%d/server-settings", workspace)
	var preview struct {
		Receipts []map[string]any `json:"receipts"`
	}
	if err := json.Unmarshal(c.expect(http.StatusOK, http.MethodPost, path+"/impact", map[string]any{"changes": list}), &preview); err != nil {
		t.Fatal(err)
	}
	c.expect(http.StatusConflict, http.MethodPatch, path, map[string]any{"changes": list})
	c.expect(http.StatusOK, http.MethodPatch, path, map[string]any{"changes": list, "receipts": preview.Receipts})
}

func TestSavedRetentionsReachTheRunningServerAndItsCleanupAtStart(t *testing.T) {
	dir := t.TempDir()
	logs := captureLog(t)
	addr, stop := runMounted(t, mountedConfig(t, dir, false))
	c := newMountedClient(t, addr)
	token := setupTokenLine.FindStringSubmatch(logs.String())
	if token == nil {
		t.Fatal("no setup token")
	}
	me := signUp(t, c, token[1])
	grace := func(c *mountedClient) float64 {
		var status struct {
			GraceDays float64 `json:"grace_days"`
		}
		if err := json.Unmarshal(c.expect(http.StatusOK, http.MethodGet, "/api/me/deletion", nil), &status); err != nil {
			t.Fatal(err)
		}
		return status.GraceDays
	}
	if got := grace(c); got != 14 {
		t.Fatalf("the grace starts at %v days", got)
	}
	lowerWithReceipts(t, c, me.workspace, "account_deletion_days", "3", "audit_retention", "30", "app_deleted_retention", "30")
	if got := grace(c); got != 3 {
		t.Fatalf("a saved grace reaches the running server as %v days", got)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}

	sqlDB, err := db.Open(context.Background(), filepath.Join(dir, db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	old, recent := time.Now().Add(-40*24*time.Hour), time.Now().Add(-20*24*time.Hour)
	for _, at := range []time.Time{old, old, recent} {
		if _, err := sqlDB.Exec(`INSERT INTO audit_events (at, action) VALUES (?, 'logout')`, retention.Stamp(at)); err != nil {
			t.Fatal(err)
		}
	}
	var space int64
	if err := sqlDB.QueryRow(`SELECT id FROM spaces WHERE kind = 'private' LIMIT 1`).Scan(&space); err != nil {
		t.Fatal(err)
	}
	res, err := sqlDB.Exec(`INSERT INTO apps (space_id, name, definition) VALUES (?, 'A', '{}')`, space)
	if err != nil {
		t.Fatal(err)
	}
	app, _ := res.LastInsertId()
	for _, at := range []time.Time{old, old, old, recent} {
		if _, err := sqlDB.Exec(`INSERT INTO records (collection_id, data, declared, deleted_at) SELECT c.id, '{}', c.version, ?2 FROM record_collections c WHERE c.app_id = ?1 AND c.name = 'records'`, app, retention.Stamp(at)); err != nil {
			t.Fatal(err)
		}
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatal(err)
	}

	addr, stop = runMounted(t, mountedConfig(t, dir, false))
	defer func() { _ = stop() }()
	c = newMountedClient(t, addr)
	c.expect(http.StatusOK, http.MethodPost, "/api/login", map[string]string{"email": "owner@example.com", "password": mountedPassword})
	if got := grace(c); got != 3 {
		t.Fatalf("after a restart the grace is %v days", got)
	}
	sqlDB, err = db.Open(context.Background(), filepath.Join(dir, db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sqlDB.Close() }()
	count := func(query string) (n int) {
		if err := sqlDB.QueryRow(query).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	deadline := time.Now().Add(20 * time.Second)
	for count(`SELECT count(*) FROM audit_events WHERE action = 'logout'`) != 1 || count(`SELECT count(*) FROM records WHERE collection_id IN (SELECT id FROM record_collections WHERE app_id IS NOT NULL AND name = 'records') AND deleted_at IS NOT NULL`) != 1 {
		if time.Now().After(deadline) {
			t.Fatalf("%d old audit events and %d deleted records remain: the cleanup at start did not read the saved retentions",
				count(`SELECT count(*) FROM audit_events WHERE action = 'logout'`), count(`SELECT count(*) FROM records WHERE collection_id IN (SELECT id FROM record_collections WHERE app_id IS NOT NULL AND name = 'records') AND deleted_at IS NOT NULL`))
		}
		time.Sleep(50 * time.Millisecond)
	}
	if count(`SELECT count(*) FROM retention_transitions`) != 0 {
		t.Fatal("the first cleanup under the saved retentions left its transition")
	}
}
