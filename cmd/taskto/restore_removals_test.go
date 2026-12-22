package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/removals"
	"taskto.ai/taskto/internal/restoreverify"
)

func removalsDataDir(t *testing.T) (dir string, member int64) {
	t.Helper()
	dir = verifyDataDir(t)
	d, err := db.Open(context.Background(), filepath.Join(dir, db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if err := d.QueryRow(`INSERT INTO users (email, name, password_hash) VALUES ('member@example.com', 'Member Person', 'x') RETURNING id`).Scan(&member); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (1, 1, 'admin'), (1, ?, 'member')`, member); err != nil {
		t.Fatal(err)
	}
	return dir, member
}

func liveServerDB(t *testing.T, dir, logDir string) *sql.DB {
	t.Helper()
	ctx := context.Background()
	recorder := removals.NewRecorder()
	d, err := db.OpenServer(ctx, filepath.Join(dir, db.FileName), nil, recorder.BeforeCommit)
	if err != nil {
		t.Fatal(err)
	}
	cfg := mustConfig(t, dir)
	appliers, stop := replayAppliers(d, cfg, nil)
	defer stop()
	if _, err := recorder.Start(ctx, d, logDir, appliers); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = d.Close()
		_ = recorder.Close()
	})
	return d
}

func mustConfig(t *testing.T, dir string) config.Config {
	t.Helper()
	cfg, err := serverConfig("", dir, func(string) string { return "" }, &bytes.Buffer{})
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func restoredDB(t *testing.T, dir string) *sql.DB {
	t.Helper()
	d, err := db.Open(context.Background(), filepath.Join(dir, db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

func count(t *testing.T, d *sql.DB, q string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := d.QueryRow(q, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestRestoreWithoutARemovalsLogRefusesAndRestoresNothing(t *testing.T) {
	archive, env := archiveOfDir(t, verifyDataDir(t))
	for name, args := range map[string][]string{
		"no directory configured": nil,
		"an empty directory":      {"-removals-log-dir", t.TempDir()},
	} {
		restored := filepath.Join(t.TempDir(), "restored")
		var stderr bytes.Buffer
		err := runRestore(context.Background(), append(args, "-data-dir", restored, archive), env, nil, &stderr)
		if err == nil || !strings.Contains(err.Error(), string(removals.ProblemMissing)) || !strings.Contains(err.Error(), "-without-removals-log") {
			t.Fatalf("%s: restore = %v, want a refusal with %s", name, err, removals.ProblemMissing)
		}
		if _, statErr := os.Stat(filepath.Join(restored, db.FileName)); statErr == nil {
			t.Fatalf("%s: the refused restore wrote the database", name)
		}
	}
}

func TestRestoreWithoutARemovalsLogGoesOnlyWithTheFlagAndIsAudited(t *testing.T) {
	archive, env := archiveOfDir(t, verifyDataDir(t))
	restored := filepath.Join(t.TempDir(), "restored")
	report := filepath.Join(t.TempDir(), "report.json")
	var stderr bytes.Buffer
	if err := runRestore(context.Background(), []string{"-without-removals-log", "-data-dir", restored, "-verify", "-report", report, archive}, env, nil, &stderr); err != nil {
		t.Fatalf("%v\n%s", err, &stderr)
	}
	d := restoredDB(t, restored)
	var details string
	if err := d.QueryRow(`SELECT details FROM audit_events WHERE action = 'restore_without_removals_log' AND workspace_id = 1 AND actor_id IS NULL`).Scan(&details); err != nil {
		t.Fatalf("the restore without the log is not in the audit log: %v", err)
	}
	if !strings.Contains(details, string(removals.ProblemMissing)) {
		t.Fatalf("details %s", details)
	}
	raw, err := os.ReadFile(report)
	if err != nil {
		t.Fatal(err)
	}
	var rep restoreverify.Report
	if err := json.Unmarshal(raw, &rep); err != nil {
		t.Fatal(err)
	}
	if s, ok := rep.Step(restoreverify.CodeRemovalsLog); !ok || s.Result != restoreverify.Skipped || s.Counts["log"] != 0 {
		t.Fatalf("the removals step = %+v, %v", s, ok)
	}
	if !strings.Contains(stderr.String(), "removals_log_missing") {
		t.Fatalf("the output doesn't say the log was missing:\n%s", &stderr)
	}
}

func TestRestoreReplaysTheRemovalsLogAndSaysSoInCountsOnly(t *testing.T) {
	dir, member := removalsDataDir(t)
	logDir := filepath.Join(t.TempDir(), "removals")
	live := liveServerDB(t, dir, logDir)
	archive, env := archiveOfDir(t, dir)
	tx, err := live.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`DELETE FROM memberships WHERE workspace_id = 1 AND user_id = ?`, member); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	restored := filepath.Join(t.TempDir(), "restored")
	report := filepath.Join(t.TempDir(), "report.json")
	var stderr bytes.Buffer
	if err := runRestore(context.Background(), []string{"-removals-log-dir", logDir, "-data-dir", restored, "-verify", "-report", report, archive}, env, nil, &stderr); err != nil {
		t.Fatalf("%v\n%s", err, &stderr)
	}
	d := restoredDB(t, restored)
	if count(t, d, `SELECT count(*) FROM memberships WHERE user_id = ?`, member) != 0 {
		t.Fatal("a member removed after the backup came back")
	}
	if count(t, d, `SELECT count(*) FROM audit_events WHERE action = 'removals_replayed' AND workspace_id = 1 AND actor_id IS NULL`) != 1 {
		t.Fatal("the replay is not in the audit log")
	}
	if !strings.Contains(stderr.String(), "removals log: 1 records after the backup: 1 re-applied") {
		t.Fatalf("the output doesn't count the replay:\n%s", &stderr)
	}
	raw, err := os.ReadFile(report)
	if err != nil {
		t.Fatal(err)
	}
	var rep restoreverify.Report
	if err := json.Unmarshal(raw, &rep); err != nil {
		t.Fatal(err)
	}
	if s, ok := rep.Step(restoreverify.CodeRemovalsLog); !ok || s.Result != restoreverify.Pass || s.Counts["applied"] != 1 {
		t.Fatalf("the removals step = %+v, %v", s, ok)
	}
	for _, never := range []string{"@", "Member Person", "Owner"} {
		if strings.Contains(stderr.String(), never) || strings.Contains(string(raw), never) {
			t.Fatalf("the restore's output holds %q:\n%s\n%s", never, &stderr, raw)
		}
	}
}

func TestRestoreRefusesALogThatNoLongerReachesTheBackup(t *testing.T) {
	dir, member := removalsDataDir(t)
	logDir := filepath.Join(t.TempDir(), "removals")
	live := liveServerDB(t, dir, logDir)
	archive, env := archiveOfDir(t, dir)
	tx, err := live.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`DELETE FROM memberships WHERE workspace_id = 1 AND user_id = ?`, member); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(logDir, removals.FileName))
	if err != nil {
		t.Fatal(err)
	}
	header, _, _ := strings.Cut(string(raw), "\n")
	shortened := strings.Replace(header, `"since":0`, `"since":9`, 1)
	if shortened == header {
		t.Fatalf("unexpected header %s", header)
	}
	if err := os.WriteFile(filepath.Join(logDir, removals.FileName), []byte(shortened+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	restored := filepath.Join(t.TempDir(), "restored")
	var stderr bytes.Buffer
	err = runRestore(context.Background(), []string{"-removals-log-dir", logDir, "-data-dir", restored, archive}, env, nil, &stderr)
	if err == nil || !strings.Contains(err.Error(), string(removals.ProblemTooShort)) {
		t.Fatalf("restore = %v, want %s", err, removals.ProblemTooShort)
	}
	if _, statErr := os.Stat(filepath.Join(restored, db.FileName)); statErr == nil {
		t.Fatal("the refused restore left the database")
	}
}

func TestTheRemovalsLogMustBeOutsideTheDataDirectory(t *testing.T) {
	root := t.TempDir()
	data := filepath.Join(root, "data")
	for _, dir := range []string{data, filepath.Join(data, "removals"), filepath.Join(root, "removals")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for logDir, wantRefused := range map[string]bool{
		filepath.Join(data, "removals"): true,
		data:                            true,
		root:                            true,
		filepath.Join(root, "removals"): false,
		filepath.Join(root, "new"):      false,
	} {
		err := removalsLogOutside(config.Config{DataDir: data, RemovalsLogDir: logDir})
		if (err != nil) != wantRefused {
			t.Errorf("log in %s: %v, want refused %v", logDir, err, wantRefused)
		}
	}
	if err := removalsLogOutside(config.Config{DataDir: data}); err != nil {
		t.Fatalf("no log: %v", err)
	}
}

func TestAServerThatCannotWriteItsRemovalsLogDoesNotStart(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes any directory")
	}
	dir, member := removalsDataDir(t)
	logDir := filepath.Join(t.TempDir(), "removals-log")
	if err := os.Mkdir(logDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(logDir, 0o700) })
	ctx := context.Background()
	recorder := removals.NewRecorder()
	d, err := db.OpenServer(ctx, filepath.Join(dir, db.FileName), nil, recorder.BeforeCommit)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	cfg := mustConfig(t, dir)
	cfg.RemovalsLogDir = logDir
	err = startRemovals(ctx, cfg, d, recorder, nil)
	if err == nil || !strings.Contains(err.Error(), string(removals.ProblemUnwritable)) || !strings.Contains(err.Error(), "docs/install.md#the-removals-log") {
		t.Fatalf("start = %v, want %s", err, removals.ProblemUnwritable)
	}
	if strings.Count(err.Error(), string(removals.ProblemUnwritable)) != 1 {
		t.Errorf("the code is repeated: %v", err)
	}
	if _, err := d.Exec(`DELETE FROM memberships WHERE user_id = ?`, member); err != nil {
		t.Fatal(err)
	}
	if n := count(t, d, `SELECT count(*) FROM removals_outbox`); n != 1 {
		t.Fatalf("a removal made before the log opened was dropped: %d in the outbox", n)
	}
}
