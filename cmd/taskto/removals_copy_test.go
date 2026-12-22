package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/backup"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/lockfile"
	"taskto.ai/taskto/internal/removals"
)

type lostMachine struct {
	dataDir, logDir string
	live            *sql.DB
	member          int64
	env             func(string) string
}

func newLostMachine(t *testing.T) *lostMachine {
	t.Helper()
	dir, member := removalsDataDir(t)
	m := &lostMachine{dataDir: dir, logDir: filepath.Join(t.TempDir(), "removals"), member: member}
	m.live = liveServerDB(t, dir, m.logDir)
	m.env = func(k string) string {
		return map[string]string{"TASKTO_DATA_DIR": m.dataDir, "TASKTO_REMOVALS_LOG_DIR": m.logDir}[k]
	}
	return m
}

func (m *lostMachine) backup(t *testing.T) (archive, said string) {
	t.Helper()
	archive = filepath.Join(t.TempDir(), "taskto.tar")
	var stderr bytes.Buffer
	if err := runBackup(context.Background(), []string{"-uncompressed", archive}, m.env, nil, &stderr); err != nil {
		t.Fatalf("taskto backup: %v\n%s", err, &stderr)
	}
	return archive, stderr.String()
}

func (m *lostMachine) inTx(t *testing.T, q string) {
	t.Helper()
	tx, err := m.live.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(q, m.member); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func (m *lostMachine) removeMember(t *testing.T) {
	t.Helper()
	m.inTx(t, `DELETE FROM memberships WHERE workspace_id = 1 AND user_id = ?`)
}

func (m *lostMachine) addMember(t *testing.T) {
	t.Helper()
	m.inTx(t, `INSERT INTO memberships (workspace_id, user_id, role) VALUES (1, ?, 'member')`)
}

type newMachine struct{ dataDir, logDir string }

func emptyMachine(t *testing.T) newMachine {
	t.Helper()
	dir := t.TempDir()
	n := newMachine{dataDir: filepath.Join(dir, "data"), logDir: filepath.Join(dir, "removals")}
	if err := os.Mkdir(n.dataDir, 0o700); err != nil {
		t.Fatal(err)
	}
	return n
}

func (n newMachine) env(k string) string {
	return map[string]string{"TASKTO_DATA_DIR": n.dataDir, "TASKTO_REMOVALS_LOG_DIR": n.logDir}[k]
}

func (n newMachine) takeLog(args ...string) (string, error) {
	var stderr bytes.Buffer
	err := runRestoreRemovalsLog(context.Background(), args, n.env, nil, &stderr)
	return stderr.String(), err
}

func (n newMachine) restore(args ...string) (string, error) {
	var stderr bytes.Buffer
	err := runRestore(context.Background(), args, n.env, nil, &stderr)
	return stderr.String(), err
}

func (n newMachine) members(t *testing.T, user int64) int64 {
	t.Helper()
	return count(t, restoredDB(t, n.dataDir), `SELECT count(*) FROM memberships WHERE user_id = ?`, user)
}

func TestANewMachineKeepsOutWhoWasRemovedBeforeTheNewestBackupWhicheverOneItRestores(t *testing.T) {
	old := newLostMachine(t)
	older, _ := old.backup(t)
	old.removeMember(t)
	newest, said := old.backup(t)
	if strings.Contains(said, "removals_log") {
		t.Fatalf("a backup with its log warned:\n%s", said)
	}
	for name, archive := range map[string]string{"the newest": newest, "an older one": older} {
		t.Run(name, func(t *testing.T) {
			n := emptyMachine(t)
			if _, err := n.restore(archive); err == nil || !strings.Contains(err.Error(), "restore-removals-log") {
				t.Fatalf("a restore with no log = %v, want a refusal that names restore-removals-log", err)
			}
			if out, err := n.takeLog(newest); err != nil || !strings.Contains(out, "1 records") {
				t.Fatalf("restore-removals-log: %v\n%s", err, out)
			}
			out, err := n.restore("-verify", "-require-sealed", archive)
			if err != nil {
				t.Fatalf("restore: %v\n%s", err, out)
			}
			if n.members(t, old.member) != 0 {
				t.Fatal("a member removed before the newest backup came back")
			}
			if !strings.Contains(out, "removals are known only up to ") {
				t.Fatalf("the restore doesn't say which removals it can't know:\n%s", out)
			}
		})
	}
}

func TestOnlyACopiedLogSaysThatLaterRemovalsAreUnknown(t *testing.T) {
	old := newLostMachine(t)
	first, _ := old.backup(t)
	sameMachine := newMachine{dataDir: filepath.Join(t.TempDir(), "data"), logDir: old.logDir}
	out, err := sameMachine.restore(first)
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if strings.Contains(out, "known only up to") {
		t.Fatalf("a restore with the live log warned of a gap:\n%s", out)
	}
}

func TestDataNewerThanTheLogSaysSinceWhenRemovalsAreUnknown(t *testing.T) {
	for name, removed := range map[string]bool{"a removal between the two": true, "none that anything shows": false} {
		t.Run(name, func(t *testing.T) {
			old := newLostMachine(t)
			withLog, _ := old.backup(t)
			if removed {
				old.removeMember(t)
			}
			old.logDir = ""
			newest, _ := old.backup(t)
			n := emptyMachine(t)
			if out, err := n.takeLog(withLog); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
			out, err := n.restore(newest)
			if err != nil || !strings.Contains(out, "removals are known only up to ") {
				t.Fatalf("restore: %v; want the time removals are unknown from:\n%s", err, out)
			}
		})
	}
}

func TestALogThatEndsBeforeTheBackupIsNotTakenForACompleteOne(t *testing.T) {
	old := newLostMachine(t)
	stale := t.TempDir()
	raw, err := os.ReadFile(filepath.Join(old.logDir, removals.FileName))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stale, removals.FileName), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	old.removeMember(t)
	archive, _ := old.backup(t)
	n := newMachine{dataDir: filepath.Join(t.TempDir(), "data"), logDir: stale}
	if out, err := n.restore(archive); err != nil || !strings.Contains(out, "removals are known only up to ") {
		t.Fatalf("restore: %v; want the warning:\n%s", err, out)
	}
}

func TestALaterRestoreOfTheNewServersOwnBackupDoesNotWarn(t *testing.T) {
	old := newLostMachine(t)
	old.removeMember(t)
	archive, _ := old.backup(t)
	n := emptyMachine(t)
	if out, err := n.takeLog(archive); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, err := n.restore(archive); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	now := &lostMachine{dataDir: n.dataDir, logDir: n.logDir, live: liveServerDB(t, n.dataDir, n.logDir), env: n.env}
	time.Sleep(1100 * time.Millisecond)
	later, said := now.backup(t)
	if strings.Contains(said, "warning") {
		t.Fatalf("the new server's backup warned:\n%s", said)
	}
	for made, warns := range map[string]bool{later: false, archive: true} {
		again := newMachine{dataDir: filepath.Join(t.TempDir(), "data"), logDir: n.logDir}
		out, err := again.restore(made)
		if err != nil || strings.Contains(out, "removals are known only up to ") != warns {
			t.Fatalf("restore: %v; want a warning %v:\n%s", err, warns, out)
		}
	}
}

func TestALaterBackupOfTheLostServerWarnsThoughTheNewOneHadStarted(t *testing.T) {
	old := newLostMachine(t)
	rehearsal, _ := old.backup(t)
	n := emptyMachine(t)
	if out, err := n.takeLog(rehearsal); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if out, err := n.restore(rehearsal); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	liveServerDB(t, n.dataDir, n.logDir)
	time.Sleep(1100 * time.Millisecond)
	newest, _ := old.backup(t)
	for _, takeLog := range []bool{false, true} {
		if takeLog {
			again := newMachine{dataDir: filepath.Join(t.TempDir(), "data"), logDir: n.logDir}
			if out, err := again.takeLog("-set-aside", newest); err != nil {
				t.Fatalf("%v\n%s", err, out)
			}
		}
		again := newMachine{dataDir: filepath.Join(t.TempDir(), "data"), logDir: n.logDir}
		out, err := again.restore(newest)
		if err != nil || !strings.Contains(out, "removals are known only up to "+stamp(madeAt(t, newest))) {
			t.Fatalf("log taken %v: restore: %v; want the warning:\n%s", takeLog, err, out)
		}
	}
}

func TestALogTheLostServerWasNotWritingIsNotKnownUpToItsBackup(t *testing.T) {
	old := newLostMachine(t)
	written, stale := old.logDir, t.TempDir()
	raw, err := os.ReadFile(filepath.Join(written, removals.FileName))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stale, removals.FileName), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	older, _ := old.backup(t)
	time.Sleep(1100 * time.Millisecond)
	old.removeMember(t)
	time.Sleep(1100 * time.Millisecond)
	old.logDir = stale
	newest, said := old.backup(t)
	if !strings.Contains(said, string(removals.ProblemBehind)) {
		t.Fatalf("the backup doesn't warn:\n%s", said)
	}
	n := emptyMachine(t)
	out, err := n.takeLog(newest)
	if err != nil || !strings.Contains(out, "warning: "+string(removals.ProblemBehind)) {
		t.Fatalf("take the log: %v; want a warning that it is incomplete:\n%s", err, out)
	}
	out, err = n.restore(older)
	if err != nil || !strings.Contains(out, "removals are known only up to "+stamp(madeAt(t, older))) {
		t.Fatalf("restore: %v; want removals known only up to the restored backup:\n%s", err, out)
	}
}

func madeAt(t *testing.T, archive string) time.Time {
	t.Helper()
	f, err := os.Open(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	m, _, err := backup.ReadRemovals(context.Background(), f)
	if err != nil {
		t.Fatal(err)
	}
	return m.Created
}

func TestALogThatDivergedIsNotKeptAsIfItWereWhole(t *testing.T) {
	old := newLostMachine(t)
	older, _ := old.backup(t)
	old.removeMember(t)
	newest, _ := old.backup(t)
	n := emptyMachine(t)
	if out, err := n.restore("-without-removals-log", older); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	forked := &lostMachine{dataDir: n.dataDir, logDir: n.logDir, live: liveServerDB(t, n.dataDir, n.logDir), member: 1}
	forked.inTx(t, `UPDATE users SET disabled_at = '2026-12-01T00:00:00.000Z' WHERE id = ?`)
	was, err := os.ReadFile(filepath.Join(n.logDir, removals.FileName))
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{newest}, {"-set-aside", newest}} {
		out, err := n.takeLog(args...)
		if err == nil {
			t.Fatalf("%v: a diverged log was accepted:\n%s", args, out)
		}
		for _, want := range []string{string(removals.ProblemDiverged), "nothing was changed", "audit log", "to a safe place", "a backup the lost server made", "everyone removed on the lost server"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%v: %v; want it to say %q", args, err, want)
			}
		}
		if now, err := os.ReadFile(filepath.Join(n.logDir, removals.FileName)); err != nil || !bytes.Equal(now, was) {
			t.Fatalf("%v: the refusal changed the log (%v)", args, err)
		}
	}
	if err := os.Rename(filepath.Join(n.logDir, removals.FileName), filepath.Join(t.TempDir(), "kept.log")); err != nil {
		t.Fatal(err)
	}
	if out, err := n.takeLog(newest); err != nil {
		t.Fatalf("what the refusal advises doesn't work: %v\n%s", err, out)
	}
	again := newMachine{dataDir: filepath.Join(t.TempDir(), "data"), logDir: n.logDir}
	if out, err := again.restore(older); err != nil || again.members(t, old.member) != 0 {
		t.Fatalf("restore after the advice: %v; the removed member must stay out\n%s", err, out)
	}
}

func TestTheLiveLogIsPreferredToABackupsCopy(t *testing.T) {
	old := newLostMachine(t)
	archive, _ := old.backup(t)
	old.removeMember(t)
	n := newMachine{dataDir: filepath.Join(t.TempDir(), "data"), logDir: old.logDir}
	out, err := n.takeLog(archive)
	if err != nil || !strings.Contains(out, "nothing was changed") {
		t.Fatalf("restore-removals-log over a newer live log: %v\n%s", err, out)
	}
	if out, err := n.restore(archive); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if n.members(t, old.member) != 0 {
		t.Fatal("the live log's later removal was lost")
	}
}

func TestTheLogOfANewMachinesEmptyServerIsReplacedOnlyWhenAsked(t *testing.T) {
	old := newLostMachine(t)
	old.removeMember(t)
	archive, _ := old.backup(t)
	empty := newLostMachine(t)
	n := newMachine{dataDir: filepath.Join(t.TempDir(), "data"), logDir: empty.logDir}
	if _, err := n.takeLog(archive); err == nil || !strings.Contains(err.Error(), string(removals.ProblemOtherInstallation)) || !strings.Contains(err.Error(), "-set-aside") {
		t.Fatalf("over another installation's log = %v, want a refusal that names -set-aside", err)
	}
	_, err := n.restore(archive)
	if err == nil {
		t.Fatal("a restore with another installation's log succeeded")
	}
	first, last := strings.Index(err.Error(), "taskto restore-removals-log -set-aside"), strings.Index(err.Error(), "-without-removals-log")
	if first < 0 || last < first || !strings.Contains(err.Error(), "Only when no backup carries one") {
		t.Fatalf("the refusal = %v; want the backup's log first and going without one last", err)
	}
	if out, err := n.takeLog("-set-aside", archive); err != nil || !strings.Contains(out, "removals.log.aside-") {
		t.Fatalf("-set-aside: %v\n%s", err, out)
	}
	if out, err := n.restore(archive); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if n.members(t, old.member) != 0 {
		t.Fatal("a member removed before the backup came back")
	}
}

func TestTheLogIsNotTakenFromABackupUnderARunningServer(t *testing.T) {
	old := newLostMachine(t)
	archive, _ := old.backup(t)
	n := emptyMachine(t)
	lock, err := lockfile.DataDir(n.dataDir)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if _, err := n.takeLog(archive); err == nil {
		t.Fatal("the removals log was replaced while a server holds the data directory")
	}
	if _, err := os.Stat(filepath.Join(n.logDir, removals.FileName)); err == nil {
		t.Fatal("the refused command wrote the log")
	}
}

func TestABackupThatCannotCarryTheLogKeepsTheDataAndSaysSo(t *testing.T) {
	for name, tc := range map[string]struct {
		logDir string
		want   removals.Problem
	}{
		"nobody told it where the log is": {"", removals.ProblemNotConfigured},
		"the log isn't there":             {t.TempDir(), removals.ProblemMissing},
	} {
		t.Run(name, func(t *testing.T) {
			old := newLostMachine(t)
			old.logDir = tc.logDir
			archive, said := old.backup(t)
			if !strings.Contains(said, string(tc.want)) {
				t.Fatalf("the backup doesn't say %s:\n%s", tc.want, said)
			}
			raw, err := os.ReadFile(filepath.Join(old.dataDir, "backup-schedule", "warnings.json"))
			if err != nil {
				t.Fatal(err)
			}
			var w backup.Warnings
			if err := json.Unmarshal(raw, &w); err != nil || w.RemovalsLogProblem != string(tc.want) {
				t.Fatalf("warnings = %s, %v; want %s", raw, err, tc.want)
			}
			n := emptyMachine(t)
			if _, err := n.takeLog(archive); err == nil || !strings.Contains(err.Error(), backup.ErrNoRemovalsLog.Error()) {
				t.Fatalf("restore-removals-log of a backup without one = %v", err)
			}
			if out, err := n.restore("-without-removals-log", archive); err != nil {
				t.Fatalf("the data of a backup without its log doesn't restore: %v\n%s", err, out)
			}
			if n.members(t, old.member) != 1 {
				t.Fatal("the restored data isn't the backup's")
			}
		})
	}
}

func TestALogTheServerIsNotWritingIsCarriedAndReported(t *testing.T) {
	old := newLostMachine(t)
	old.removeMember(t)
	old.addMember(t)
	stale := t.TempDir()
	raw, err := os.ReadFile(filepath.Join(old.logDir, removals.FileName))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stale, removals.FileName), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	old.removeMember(t)
	old.logDir = stale
	archive, said := old.backup(t)
	if !strings.Contains(said, string(removals.ProblemBehind)) {
		t.Fatalf("the backup doesn't say %s:\n%s", removals.ProblemBehind, said)
	}
	if out, err := emptyMachine(t).takeLog(archive); err != nil {
		t.Fatalf("the log that was behind isn't in the backup: %v\n%s", err, out)
	}
}

func TestTheRemovalsLogIsNotPutInsideTheDataDirectory(t *testing.T) {
	old := newLostMachine(t)
	archive, _ := old.backup(t)
	n := emptyMachine(t)
	for name, args := range map[string][]string{
		"inside the data directory": {"-removals-log-dir", filepath.Join(n.dataDir, "removals"), archive},
		"a relative directory":      {"-removals-log-dir", "removals", archive},
	} {
		if out, err := n.takeLog(args...); err == nil {
			t.Fatalf("%s was accepted:\n%s", name, out)
		}
	}
	if _, err := os.Stat(filepath.Join(n.dataDir, db.FileName)); err == nil {
		t.Fatal("restore-removals-log wrote data")
	}
}

func TestTheArchiveOnStandardInputIsReadToItsEnd(t *testing.T) {
	old := newLostMachine(t)
	archive, _ := old.backup(t)
	raw, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		dir     string
		refused bool
	}{
		"put in place": {dir: filepath.Join(t.TempDir(), "removals")},
		"refused":      {dir: newLostMachine(t).logDir, refused: true},
	} {
		in := bytes.NewReader(raw)
		var said bytes.Buffer
		n := newMachine{dataDir: filepath.Join(t.TempDir(), "data"), logDir: tc.dir}
		err := runRestoreRemovalsLog(context.Background(), []string{"-"}, n.env, in, &said)
		if (err != nil) != tc.refused {
			t.Fatalf("%s: %v\n%s", name, err, said.String())
		}
		if in.Len() != 0 {
			t.Errorf("%s: %d of %d bytes were left unread, which fails the client that sends them", name, in.Len(), len(raw))
		}
	}
}

func TestTheScheduleTakesTheRemovalsLogsDirectoryFromItsConfigFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in for restic is a shell script")
	}
	dir := t.TempDir()
	data, logDir, seen := filepath.Join(dir, "data"), filepath.Join(dir, "removals"), filepath.Join(dir, "seen")
	if err := os.Mkdir(data, 0o700); err != nil {
		t.Fatal(err)
	}
	program := filepath.Join(dir, "restic")
	script := "#!/bin/sh\nprintf '%s' \"$TASKTO_REMOVALS_LOG_DIR\" > '" + seen + "'\necho '{\"message_type\":\"summary\",\"snapshot_id\":\"abc\"}'\n"
	if err := os.WriteFile(program, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, "taskto.conf")
	if err := os.WriteFile(file, []byte("data_dir = \""+data+"\"\nremovals_log_dir = \""+logDir+"\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TASKTO_REMOVALS_LOG_DIR", "")
	var said bytes.Buffer
	if err := runBackupSchedule(context.Background(), []string{"-config", file, "-restic", program, "-now"}, func(string) string { return "" }, &said); err != nil {
		t.Fatalf("%v\n%s", err, said.String())
	}
	if got, err := os.ReadFile(seen); err != nil || string(got) != logDir {
		t.Fatalf("the backup was given %q, %v; want %q", got, err, logDir)
	}
}
