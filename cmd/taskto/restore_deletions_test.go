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
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/accountdeletion"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/restoreverify"
	"taskto.ai/taskto/internal/schedule"
)

const stampLayout = "2006-01-02T15:04:05.000Z"

type pendingDeletions struct {
	due, started, later int64
	duePurgeAt          string
	laterPurgeAt        string
}

func deletionsInTheBackup(t *testing.T, dir string) pendingDeletions {
	t.Helper()
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(dir, db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	past := time.Now().UTC().Add(-48 * time.Hour)
	p := pendingDeletions{
		duePurgeAt:   past.Format(stampLayout),
		laterPurgeAt: time.Now().UTC().Add(400 * 24 * time.Hour).Format(stampLayout),
	}
	add := func(email string) int64 {
		var id int64
		if err := d.QueryRow(`INSERT INTO users (email, name, password_hash, disabled_at) VALUES (?, 'Leaving Person', 'x', ?) RETURNING id`,
			email, past.Add(-30*24*time.Hour).Format(stampLayout)).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if _, err := d.Exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (1, ?, 'member')`, id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	p.due, p.started, p.later = add("due@example.com"), add("started@example.com"), add("later@example.com")
	requested := past.Add(-30 * 24 * time.Hour).Format(stampLayout)
	for _, row := range []struct {
		user           int64
		purgeAt        string
		purgeStartedAt any
	}{{p.due, p.duePurgeAt, nil}, {p.started, p.duePurgeAt, p.duePurgeAt}, {p.later, p.laterPurgeAt, nil}} {
		if _, err := d.Exec(`INSERT INTO account_deletions (user_id, requested_at, purge_at, purge_started_at) VALUES (?, ?, ?, ?)`,
			row.user, requested, row.purgeAt, row.purgeStartedAt); err != nil {
			t.Fatal(err)
		}
	}
	purges := accountdeletion.New(accountdeletion.Options{DB: d, DataDir: dir, Scheduler: schedule.New(d, access.New(d, nil), schedule.Options{})})
	if err := purges.Attach(); err != nil {
		t.Fatal(err)
	}
	tx, err := d.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if err := purges.SchedulePurge(ctx, tx, p.due, 1, past); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestARestorePutsOffEveryPurgeDueBeforeTheGraceSoACancelledDeletionCanBeCancelledAgain(t *testing.T) {
	for name, withLog := range map[string]bool{"with the removals log": true, "without it": false} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			dir, _ := removalsDataDir(t)
			p := deletionsInTheBackup(t, dir)
			logDir := filepath.Join(t.TempDir(), "removals")
			live := liveServerDB(t, dir, logDir)
			archive, env := archiveOfDir(t, dir)
			tx, err := live.Begin()
			if err != nil {
				t.Fatal(err)
			}
			if _, err := tx.Exec(`DELETE FROM account_deletions WHERE user_id = ?`, p.due); err != nil {
				t.Fatal(err)
			}
			if _, err := tx.Exec(`UPDATE users SET disabled_at = NULL WHERE id = ?`, p.due); err != nil {
				t.Fatal(err)
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}

			args := []string{"-removals-log-dir", logDir}
			if !withLog {
				args = []string{"-without-removals-log"}
			}
			restored := filepath.Join(t.TempDir(), "restored")
			report := filepath.Join(t.TempDir(), "report.json")
			grace := 9 * 24 * time.Hour
			restoreEnv := func(k string) string {
				if k == "TASKTO_ACCOUNT_DELETION_DAYS" {
					return "9"
				}
				return env(k)
			}
			before := time.Now().UTC().Truncate(time.Millisecond)
			var stderr bytes.Buffer
			if err := runRestore(ctx, append(args, "-data-dir", restored, "-verify", "-report", report, archive), restoreEnv, nil, &stderr); err != nil {
				t.Fatalf("%v\n%s", err, &stderr)
			}
			after := time.Now().UTC()
			d := restoredDB(t, restored)

			purgeAt := func(user int64) (string, bool) {
				var at string
				var started bool
				if err := d.QueryRow(`SELECT purge_at, purge_started_at IS NOT NULL FROM account_deletions WHERE user_id = ?`, user).Scan(&at, &started); err != nil {
					t.Fatalf("the deletion of user %d is no longer pending: %v", user, err)
				}
				return at, started
			}
			at, started := purgeAt(p.due)
			due, err := time.Parse(stampLayout, at)
			if err != nil {
				t.Fatal(err)
			}
			if started || due.Before(before.Add(grace)) || due.After(after.Add(grace)) {
				t.Fatalf("the deletion due before the restore is due at %s (started %v); want the restore time plus %s, between %s and %s",
					at, started, grace, before.Add(grace), after.Add(grace))
			}
			if at, _ := purgeAt(p.started); at != p.duePurgeAt {
				t.Fatalf("a purge already started was moved to %s", at)
			}
			if at, _ := purgeAt(p.later); at != p.laterPurgeAt {
				t.Fatalf("a deletion due after the grace was moved to %s", at)
			}

			action, want := "removals_replayed", `"deletions_delayed":1`
			if !withLog {
				action = "restore_without_removals_log"
			}
			var details string
			if err := d.QueryRow(`SELECT details FROM audit_events WHERE action = ? AND workspace_id = 1 AND actor_id IS NULL`, action).Scan(&details); err != nil {
				t.Fatalf("no %s event: %v", action, err)
			}
			if !strings.Contains(details, want) {
				t.Fatalf("%s details = %s, want %s", action, details, want)
			}
			for _, never := range []string{"@example.com", "Leaving Person", `"user`} {
				if strings.Contains(details, never) || strings.Contains(stderr.String(), never) {
					t.Fatalf("the restore names the account (%q):\n%s\n%s", never, details, &stderr)
				}
			}
			if !strings.Contains(stderr.String(), "1 pending account deletions were due before the restore time plus the grace period") {
				t.Fatalf("the output doesn't say a purge was put off:\n%s", &stderr)
			}
			raw, err := os.ReadFile(report)
			if err != nil {
				t.Fatal(err)
			}
			var rep restoreverify.Report
			if err := json.Unmarshal(raw, &rep); err != nil {
				t.Fatal(err)
			}
			if s, ok := rep.Step(restoreverify.CodeRemovalsLog); !ok || s.Counts["deletions_delayed"] != 1 {
				t.Fatalf("the removals step = %+v, %v", s, ok)
			}

			nextStart(t, d, restored, p.due, due)
		})
	}
}

func nextStart(t *testing.T, d *sql.DB, dir string, user int64, due time.Time) {
	t.Helper()
	ctx := context.Background()
	scheduler := schedule.New(d, access.New(d, nil), schedule.Options{})
	purges := accountdeletion.New(accountdeletion.Options{DB: d, DataDir: dir, Scheduler: scheduler})
	if err := purges.Attach(); err != nil {
		t.Fatal(err)
	}
	if err := purges.Reconcile(ctx); err != nil {
		t.Fatal(err)
	}
	purgeErr := purges.Purge(ctx, user)
	var started bool
	if err := d.QueryRow(`SELECT purge_started_at IS NOT NULL FROM account_deletions WHERE user_id = ?`, user).Scan(&started); err != nil {
		t.Fatalf("the account was purged at the next start: %v", err)
	}
	if started {
		t.Fatal("the purge began at the next start, before the restore time plus the grace")
	}
	if purgeErr != nil {
		t.Fatal(purgeErr)
	}
	var runAt string
	if err := d.QueryRow(`SELECT run_at FROM scheduled_jobs WHERE user_id = ? AND kind = ? AND state = 'pending'`, user, string(accountdeletion.Kind)).Scan(&runAt); err != nil {
		t.Fatalf("no pending purge job: %v", err)
	}
	if runAt != due.Format(stampLayout) {
		t.Fatalf("the purge job runs at %s, want %s", runAt, due.Format(stampLayout))
	}
}
