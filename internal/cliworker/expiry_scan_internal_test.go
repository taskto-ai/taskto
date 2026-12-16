//go:build unix

package cliworker

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

const scanSession = "bbfca98b-2d6e-4126-9b12-f2be0cba921e"

func scanFixture(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func scanGone(t *testing.T, path string) bool {
	t.Helper()
	_, err := os.Lstat(path)
	return os.IsNotExist(err)
}

func TestTranscriptScanSkipsAnOverCapDirectoryAndStillReachesLaterOnes(t *testing.T) {
	root := t.TempDir()
	cwd := "/work/c7"
	for i := range 5 {
		scanFixture(t, filepath.Join(root, "2026", "12", "14", fmt.Sprintf("rollout-2026-12-14T00-00-0%d-aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa.jsonl", i)), "{}")
	}
	genuine := filepath.Join(root, "2026", "12", "15", "rollout-2026-12-15T02-03-04-"+scanSession+".jsonl")
	scanFixture(t, genuine, fmt.Sprintf(`{"type":"session_meta","payload":{"id":%q,"cwd":%q}}`, scanSession, cwd))
	top, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer top.Close()
	scan := &transcriptScan{dirCap: 3, budget: 100}
	x := Expiry{CLI: Codex, Slot: "1", Session: scanSession}
	if err := x.expireTranscripts(top, cwd, 3, scan); err != nil {
		t.Fatal(err)
	}
	if scan.skipped != 1 || !scanGone(t, genuine) {
		t.Fatalf("skipped %d, genuine gone %t", scan.skipped, scanGone(t, genuine))
	}
}

func TestTranscriptScanEndsWithATerminalOutcomeWhenItsBudgetRunsOut(t *testing.T) {
	root := t.TempDir()
	for i := range 4 {
		scanFixture(t, filepath.Join(root, "2026", "12", fmt.Sprintf("%02d", i+1), "x"), "{}")
	}
	top, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer top.Close()
	scan := &transcriptScan{dirCap: 100, budget: 3}
	x := Expiry{CLI: Codex, Slot: "1", Session: scanSession}
	if err := x.expireTranscripts(top, "/work/c7", 3, scan); err != nil {
		t.Fatal(err)
	}
	if scan.skipped == 0 {
		t.Fatal("the exhausted budget was not reported")
	}
}

func TestClaudeTranscriptLookupDoesNotListTheProjectFolder(t *testing.T) {
	root := t.TempDir()
	cwd := "/work/c7"
	for i := range 6 {
		scanFixture(t, filepath.Join(root, "project", fmt.Sprintf("other-%d.jsonl", i)), "{}")
	}
	genuine := filepath.Join(root, "project", scanSession+".jsonl")
	scanFixture(t, genuine, fmt.Sprintf(`{"type":"user","cwd":%q,"sessionId":%q}`, cwd, scanSession))
	top, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer top.Close()
	scan := &transcriptScan{dirCap: 3, budget: 100}
	x := Expiry{CLI: Claude, Slot: "1", Session: scanSession}
	if err := x.expireTranscripts(top, cwd, 1, scan); err != nil {
		t.Fatal(err)
	}
	if scan.skipped != 0 || !scanGone(t, genuine) {
		t.Fatalf("skipped %d, genuine gone %t", scan.skipped, scanGone(t, genuine))
	}
}
