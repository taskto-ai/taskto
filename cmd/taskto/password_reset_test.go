//go:build unix

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/lockfile"
)

func TestPasswordResetCommand(t *testing.T) {
	logs := captureLog(t)
	cfg := config.Default()
	cfg.Addr = "127.0.0.1:0"
	cfg.DataDir = t.TempDir()
	addr, stop := startRun(t, cfg)
	match := setupTokenLine.FindStringSubmatch(logs.String())
	if match == nil || postSetup(t, addr, match[1]) != http.StatusCreated {
		t.Fatal("setup failed")
	}
	args := []string{"-data-dir", cfg.DataDir, "-url", "https://example.com", "owner@example.com"}
	var out, stderr bytes.Buffer
	if err := runPasswordReset(context.Background(), args, func(string) string { return "" }, &out, &stderr); !errors.Is(err, lockfile.ErrLocked) {
		t.Fatalf("running server: %v", err)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if err := runPasswordReset(context.Background(), args, func(string) string { return "" }, &out, &stderr); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(out.String(), "\n")
	token, ok := strings.CutPrefix(lines[0], "https://example.com/reset-password#")
	if !ok || token == "" {
		t.Fatal("missing reset link")
	}
	addr, stop = startRun(t, cfg)
	t.Cleanup(func() {
		if err := stop(); err != nil {
			t.Error(err)
		}
	})
	for _, want := range []int{http.StatusOK, http.StatusNotFound} {
		body, _ := json.Marshal(map[string]string{"token": token, "password": "fake-new-password"})
		resp, err := http.Post("http://"+addr+"/api/password-reset", "application/json", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != want {
			t.Fatalf("reset status %d, want %d", resp.StatusCode, want)
		}
	}
}
