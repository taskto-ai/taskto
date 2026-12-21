package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/knowledge"
)

const syntheticSpaces = 200

func TestWarmStartTimeWithSyntheticSpaces(t *testing.T) {
	ctx := context.Background()
	cfg := config.Default()
	cfg.Addr = "127.0.0.1:0"
	cfg.DataDir = t.TempDir()
	sqlDB, err := db.Open(ctx, filepath.Join(cfg.DataDir, db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dbtest.Migrate(ctx, sqlDB); err != nil {
		t.Fatal(err)
	}
	if _, err := sqlDB.ExecContext(ctx, `INSERT INTO workspaces (id, name) VALUES (1, 'W1')`); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= syntheticSpaces; i++ {
		if _, err := sqlDB.ExecContext(ctx, `INSERT INTO spaces (id, workspace_id, kind, name) VALUES (?, 1, 'shared', ?)`, i, fmt.Sprintf("S%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	spaces, err := allSpaces(sqlDB)(ctx)
	if err != nil || len(spaces) != syntheticSpaces {
		t.Fatalf("allSpaces = %d, %v", len(spaces), err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatal(err)
	}
	seed := knowledge.New(cfg.DataDir, knowledge.Options{})
	for _, sp := range spaces {
		sp.Access = access.Write
		if _, err := seed.Put(ctx, sp, "a.md", []byte("synthetic"), "", warmAuthor, ""); err != nil {
			t.Fatal(err)
		}
	}

	began := time.Now()
	addr, stop := startRun(t, cfg)
	listening := time.Since(began)
	var healthyAt, readyAt time.Duration
	deadline := time.Now().Add(2 * time.Minute)
	for readyAt == 0 {
		if time.Now().After(deadline) {
			t.Fatal("the server never became ready")
		}
		if healthyAt == 0 {
			if got := getHealthz(t, addr); got["status"] == "ok" {
				healthyAt = time.Since(began)
			}
		}
		status, body := getReady(t, addr)
		switch {
		case status == http.StatusOK && body["ready"] == true:
			readyAt = time.Since(began)
		case status != http.StatusServiceUnavailable || body["ready"] != false:
			t.Fatalf("/healthz/ready = %d %v", status, body)
		default:
			time.Sleep(5 * time.Millisecond)
		}
	}
	t.Logf("E3 warm start with %d spaces: listening %s, /healthz ok %s, ready %s", syntheticSpaces, listening.Round(time.Millisecond), healthyAt.Round(time.Millisecond), readyAt.Round(time.Millisecond))
	if status, body := getReady(t, addr); status != http.StatusOK || !reflect.DeepEqual(body["warming"], []any{}) || !reflect.DeepEqual(body["failed"], []any{}) {
		t.Fatalf("ready is not for good: %d %v", status, body)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
}

func getReady(t *testing.T, addr string) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://"+addr+"/healthz/ready", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var body map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, body
}
