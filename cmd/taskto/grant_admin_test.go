package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/lockfile"
	"taskto.ai/taskto/internal/removals"
	"taskto.ai/taskto/internal/restoreverify"
)

func TestAReplayThatLeavesTheSetupWorkspaceWithNoAdminWarnsAndGrantAdminGivesAnOperatorBack(t *testing.T) {
	ctx := context.Background()
	dir, member := removalsDataDir(t)
	logDir := filepath.Join(t.TempDir(), "removals")
	live := liveServerDB(t, dir, logDir)
	if _, err := live.Exec(`UPDATE workspaces SET is_setup = 1 WHERE id = 1`); err != nil {
		t.Fatal(err)
	}
	archive, env := archiveOfDir(t, dir)
	tx, err := live.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`UPDATE memberships SET role = 'admin' WHERE workspace_id = 1 AND user_id = ?`, member); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`DELETE FROM memberships WHERE workspace_id = 1 AND user_id = 1`); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	restored := filepath.Join(t.TempDir(), "restored")
	report := filepath.Join(t.TempDir(), "report.json")
	var stderr bytes.Buffer
	if err = runRestore(ctx, []string{"-removals-log-dir", logDir, "-data-dir", restored, "-verify", "-report", report, archive}, env, nil, &stderr); err != nil {
		t.Fatalf("%v\n%s", err, &stderr)
	}
	if !strings.Contains(stderr.String(), "warning "+removals.WarningNoAdmin+": 1 workspaces have no admin left after the replay (ids 1)") || !strings.Contains(stderr.String(), "taskto grant-admin") {
		t.Fatalf("the restore doesn't warn that a workspace has no admin:\n%s", &stderr)
	}
	raw, err := os.ReadFile(report)
	if err != nil {
		t.Fatal(err)
	}
	var rep restoreverify.Report
	if err := json.Unmarshal(raw, &rep); err != nil {
		t.Fatal(err)
	}
	if len(rep.Warnings) != 1 || rep.Warnings[0] != (restoreverify.Warning{Code: removals.WarningNoAdmin, Count: 1}) {
		t.Fatalf("the verify report's warnings = %+v", rep.Warnings)
	}
	if s, _ := rep.Step(restoreverify.CodeRemovalsLog); s.Counts["left_without_admin"] != 1 {
		t.Fatalf("the removals step = %+v", s)
	}
	d := restoredDB(t, restored)
	if count(t, d, `SELECT count(*) FROM memberships WHERE workspace_id = 1 AND role = 'admin'`) != 0 {
		t.Fatal("the scenario didn't leave the setup workspace without an admin")
	}
	renv := func(k string) string { return map[string]string{"TASKTO_DATA_DIR": restored}[k] }
	grant := func(args ...string) (string, error) {
		var out, errOut bytes.Buffer
		err := runGrantAdmin(ctx, args, renv, &out, &errOut)
		return out.String(), err
	}
	lock, err := lockfile.DataDir(restored)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := grant("-workspace", "1", "owner@example.com"); err == nil {
		t.Fatal("grant-admin ran while the data directory was locked, as by a running server")
	}
	_ = lock.Close()
	for name, args := range map[string][]string{
		"no such account":   {"-workspace", "1", "nobody@example.com"},
		"no such workspace": {"-workspace", "99", "owner@example.com"},
		"no workspace":      {"owner@example.com"},
	} {
		if _, err := grant(args...); err == nil {
			t.Fatalf("%s: granted", name)
		}
	}
	if n := count(t, d, `SELECT count(*) FROM audit_events WHERE action = 'admin_granted_by_host'`); n != 0 {
		t.Fatalf("refused grants recorded %d events", n)
	}
	out, err := grant("-workspace", "1", "owner@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if out != "taskto grant-admin: owner@example.com was added as an admin to workspace 1; recorded in its audit log\n" {
		t.Fatalf("output %q", out)
	}
	if ok, err := auth.IsOperatorIn(ctx, d, 1); err != nil || !ok {
		t.Fatalf("the account is not the server's operator again: %v, %v", ok, err)
	}
	var details string
	if err := d.QueryRow(`SELECT details FROM audit_events WHERE action = 'admin_granted_by_host' AND workspace_id = 1 AND target_id = 1 AND actor_id IS NULL`).Scan(&details); err != nil {
		t.Fatal(err)
	}
	if details != `{"new_member":true}` {
		t.Fatalf("details %s", details)
	}
	if _, err := grant("-workspace", "1", "owner@example.com"); err == nil || !strings.Contains(err.Error(), "already an admin") {
		t.Fatalf("a second grant = %v", err)
	}
	out, err = grant("-workspace", "1", "member@example.com")
	if err != nil || !strings.Contains(out, "member@example.com is now an admin of workspace 1") {
		t.Fatalf("promoting a member: %q, %v", out, err)
	}
	if n := count(t, d, `SELECT count(*) FROM audit_events WHERE action = 'admin_granted_by_host'`); n != 2 {
		t.Fatalf("%d grant events, want 2", n)
	}
}
