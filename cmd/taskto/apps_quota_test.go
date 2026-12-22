package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/apps"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/quota"
)

func runAppActionThroughTheServer(t *testing.T, userQuota int64) (records int64, err error) {
	t.Helper()
	cfg := config.Default()
	cfg.Addr = "127.0.0.1:0"
	cfg.DataDir = t.TempDir()
	cfg.StorageQuotaUser = userQuota
	addr, stop := startRun(t, cfg)
	t.Cleanup(func() {
		if err := stop(); err != nil {
			t.Error(err)
		}
	})
	sqlDB, openErr := db.Open(t.Context(), filepath.Join(cfg.DataDir, db.FileName))
	if openErr != nil {
		t.Fatal(openErr)
	}
	defer func() { _ = sqlDB.Close() }()
	scalar := func(q string, args ...any) int64 {
		t.Helper()
		var v int64
		if err := sqlDB.QueryRow(q, args...).Scan(&v); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return v
	}
	token := auth.AccessTokenPrefix + "alice"
	sum := sha256.Sum256([]byte(token))
	workspace := scalar(`INSERT INTO workspaces (name) VALUES ('One') RETURNING id`)
	user := scalar(`INSERT INTO users (email, name, password_hash) VALUES ('alice@example.com', 'alice', 'x') RETURNING id`)
	scalar(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member') RETURNING user_id`, workspace, user)
	scalar(`INSERT INTO access_tokens (user_id, workspace_id, name, token_hash) VALUES (?, ?, 'cli', ?) RETURNING id`, user, workspace, hex.EncodeToString(sum[:]))
	space := scalar(`SELECT id FROM spaces WHERE workspace_id = ? AND owner_id = ?`, workspace, user)

	call := func(tool string, args map[string]any) (map[string]any, error) {
		t.Helper()
		out, err := callRecordsTool(t.Context(), &url.URL{Scheme: "http", Host: addr, Path: "/mcp"}, token, tool, args)
		if err != nil {
			return nil, err
		}
		var v map[string]any
		if err := json.Unmarshal([]byte(out), &v); err != nil {
			t.Fatalf("%s: %q: %v", tool, out, err)
		}
		return v, nil
	}
	examples, err := apps.Examples()
	if err != nil {
		t.Fatal(err)
	}
	definition, err := json.Marshal(examples[0].Definition)
	if err != nil {
		t.Fatal(err)
	}
	var draft map[string]any
	if err := json.Unmarshal(definition, &draft); err != nil {
		t.Fatal(err)
	}
	draft["definition_version"] = 2
	draft["actions"] = map[string]any{
		"add_expense":    map[string]any{"kind": "insert"},
		"edit_expense":   map[string]any{"kind": "update"},
		"delete_expense": map[string]any{"kind": "delete"},
	}
	created, err := call("create_app", map[string]any{"space_id": space, "name": "Expenses", "definition": draft})
	if err != nil {
		t.Fatal(err)
	}
	app := int64(created["id"].(float64))
	scalar(`INSERT INTO app_releases (app_id, number, definition, definition_version, requires)
		SELECT id, 1, definition, json_extract(definition, '$.definition_version'), json_extract(definition, '$.requires') FROM apps WHERE id = ? RETURNING app_id`, app)
	scalar(`UPDATE apps SET live_release = 1, live_at = updated_at, draft_differs = 0 WHERE id = ? RETURNING id`, app)

	_, err = call("run_app_action", map[string]any{
		"space_id": space, "app_id": app, "action": "add_expense", "expected_release": 1,
		"context": map[string]any{"description": "Lunch", "amount": 12},
	})
	return scalar(`SELECT count(*) FROM records`), err
}

func TestAnAgentsAppActionIsHeldToTheStorageQuota(t *testing.T) {
	if records, err := runAppActionThroughTheServer(t, 0); err != nil || records != 1 {
		t.Fatalf("with no quota: %d records, %v", records, err)
	}
	records, err := runAppActionThroughTheServer(t, 1)
	if err == nil {
		t.Fatalf("a full space took %d records from an agent's action", records)
	}
	if !strings.Contains(err.Error(), quota.ErrExceeded.Error()) || records != 0 {
		t.Fatal(errors.Join(err, fmt.Errorf("%d records", records)))
	}
}
