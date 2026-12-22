package backup

import (
	"archive/tar"
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/db"
)

func givenLog(c RemovalsCopy) RemovalsSource {
	return func(context.Context, string) (RemovalsCopy, error) { return c, nil }
}

func TestAnArchiveCarriesTheRemovalsLogAndARestoreLeavesItOutOfTheData(t *testing.T) {
	f := newFixture(t)
	for _, uncompressed := range []bool{false, true} {
		archive, res := backupWith(t, f.dir, Options{Uncompressed: uncompressed, Removals: givenLog(RemovalsCopy{Log: []byte("the log\n")})})
		if !res.RemovalsCarried || res.RemovalsProblem != "" {
			t.Fatalf("result %+v", res)
		}
		names := entries(t, archive.Bytes())
		if at := slices.Index(names, removalsName); at < 0 || names[at-1] != db.FileName {
			t.Fatalf("entries %v, want the log right after the database", names)
		}
		m, c, err := ReadRemovals(context.Background(), bytes.NewReader(archive.Bytes()))
		if err != nil || string(c.Log) != "the log\n" || m.Version != "v-test" {
			t.Fatalf("read %+v, %+v, %v", m, c, err)
		}
		dir := t.TempDir()
		if _, err := Restore(context.Background(), archive, dir); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(dir, removalsName)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("the restore wrote the log into the data directory: %v", err)
		}
	}
}

func TestTheRemovalsLogIsCopiedAfterTheDatabaseOfTheSameBackup(t *testing.T) {
	f := newFixture(t)
	live, err := db.Open(context.Background(), filepath.Join(f.dir, db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	if _, err := live.Exec(`CREATE TABLE order_probe (n INTEGER)`); err != nil {
		t.Fatal(err)
	}
	seen := -1
	source := func(_ context.Context, database string) (RemovalsCopy, error) {
		snap, err := sql.Open("sqlite", database)
		if err != nil {
			return RemovalsCopy{}, err
		}
		defer snap.Close()
		seen = count(t, snap, `SELECT count(*) FROM order_probe`)
		_, err = live.Exec(`INSERT INTO order_probe VALUES (1)`)
		return RemovalsCopy{Log: []byte("x\n")}, err
	}
	archive, _ := backupWith(t, f.dir, Options{Removals: source})
	if seen != 0 {
		t.Fatalf("the source saw %d rows in the snapshot it was given, want the snapshot made before it", seen)
	}
	if n := count(t, restoredServer(t, archive), `SELECT count(*) FROM order_probe`); n != 0 {
		t.Fatal("the database in the backup is newer than its copy of the log")
	}
}

func TestTheRemovalsLogsProblemAndMarkGoWithItsCopy(t *testing.T) {
	f := newFixture(t)
	mark := strings.Repeat("A", 26)
	for name, tc := range map[string]struct{ given, want RemovalsCopy }{
		"both":         {given: RemovalsCopy{Problem: "removals_log_behind", Adoption: mark}, want: RemovalsCopy{Problem: "removals_log_behind", Adoption: mark}},
		"neither":      {},
		"not a code":   {given: RemovalsCopy{Problem: "it broke"}, want: RemovalsCopy{Problem: removalsUnknown}},
		"not our mark": {given: RemovalsCopy{Adoption: "a mark"}},
	} {
		tc.given.Log, tc.want.Log = []byte("the log\n"), []byte("the log\n")
		archive, _ := backupWith(t, f.dir, Options{Uncompressed: true, Removals: givenLog(tc.given)})
		_, got, err := ReadRemovals(context.Background(), bytes.NewReader(archive.Bytes()))
		if err != nil || !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: read %+v, %v; want %+v", name, got, err, tc.want)
		}
		var seen RemovalsCopy
		_, err = RestoreWith(context.Background(), bytes.NewReader(archive.Bytes()), filepath.Join(t.TempDir(), "data"), func(_ context.Context, e Extracted) error {
			seen = e.Removals
			return nil
		})
		if err != nil || seen.Problem != tc.want.Problem || seen.Adoption != tc.want.Adoption {
			t.Errorf("%s: the restore was told %+v, %v; want %+v", name, seen, err, tc.want)
		}
	}
}

func TestABackupWithoutItsRemovalsLogKeepsTheDataAndSaysWhy(t *testing.T) {
	f := newFixture(t)
	archive, res := backupWith(t, f.dir, Options{Removals: givenLog(RemovalsCopy{Problem: "removals_log_missing"})})
	if res.RemovalsCarried || res.RemovalsProblem != "removals_log_missing" || len(res.Databases) == 0 {
		t.Fatalf("result %+v", res)
	}
	if _, _, err := ReadRemovals(context.Background(), bytes.NewReader(archive.Bytes())); !errors.Is(err, ErrNoRemovalsLog) {
		t.Fatalf("read = %v, want %v", err, ErrNoRemovalsLog)
	}
	if _, err := Restore(context.Background(), archive, t.TempDir()); err != nil {
		t.Fatalf("the data of a backup without the log doesn't restore: %v", err)
	}
}

func TestReadingTheRemovalsLogOfABadArchiveIsAnError(t *testing.T) {
	m := &Manifest{Format: format, Version: "v"}
	for name, tc := range map[string]struct {
		archive []byte
		want    string
	}{
		"not an archive":    {[]byte("hello"), "not a taskto.ai backup"},
		"cut before it":     {rawArchive(t, false, m, entry{name: "a", typeflag: tar.TypeReg, body: "x"}), "incomplete"},
		"it is a directory": {archiveOf(t, m, entry{name: db.FileName, typeflag: tar.TypeReg, body: "x"}, entry{name: removalsName, typeflag: tar.TypeDir}), "isn't a file"},
	} {
		if _, _, err := ReadRemovals(context.Background(), bytes.NewReader(tc.archive)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: %v, want %q", name, err, tc.want)
		}
	}
	link := archiveOf(t, m, entry{name: removalsName, typeflag: tar.TypeSymlink, linkname: "/etc/passwd"})
	if _, err := Restore(context.Background(), bytes.NewReader(link), t.TempDir()); err == nil {
		t.Error("a restore took a link in the log's place")
	}
}

func TestALogLeftInTheDataDirectoryByAnOlderVersionIsNotTakenForTheBackups(t *testing.T) {
	stray := entry{name: removalsName, typeflag: tar.TypeReg, body: "stale"}
	data := entry{name: db.FileName, typeflag: tar.TypeReg, body: "x"}
	m := &Manifest{Format: format, Version: "v1.1.0"}
	if _, c, err := ReadRemovals(context.Background(), bytes.NewReader(archiveOf(t, m, stray, data))); !errors.Is(err, ErrNoRemovalsLog) {
		t.Fatalf("read %q, %v; want %v", c.Log, err, ErrNoRemovalsLog)
	}
	carried := entry{name: removalsName, typeflag: tar.TypeReg, body: "carried"}
	if _, c, err := ReadRemovals(context.Background(), bytes.NewReader(archiveOf(t, m, stray, data, carried))); err != nil || string(c.Log) != "carried" {
		t.Fatalf("read %q, %v; want the log after the database", c.Log, err)
	}
}

func TestTheRemovalsLogsEntryIsTheSameInEveryBackupOfTheSameLog(t *testing.T) {
	f := newFixture(t)
	var last []byte
	for range 2 {
		archive, _ := backupWith(t, f.dir, Options{Uncompressed: true, Removals: givenLog(RemovalsCopy{Log: []byte("the log\n")})})
		at := bytes.Index(archive.Bytes(), []byte(removalsName))
		if at < 0 {
			t.Fatal("the archive has no removals log")
		}
		got := bytes.Clone(archive.Bytes()[at : at+1024])
		if last != nil && !bytes.Equal(got, last) {
			t.Fatal("the entry changes from one backup to the next, so a repository stores the data around it again each time")
		}
		last = got
		time.Sleep(1100 * time.Millisecond)
	}
}

func TestTheScheduleTellsItsBackupWhereTheRemovalsLogIs(t *testing.T) {
	dir := t.TempDir()
	seen := filepath.Join(dir, "seen")
	program := filepath.Join(dir, "restic")
	script := "#!/bin/sh\nprintf '%s' \"$TASKTO_REMOVALS_LOG_DIR|$KEPT\" > '" + seen + "'\necho '{\"message_type\":\"summary\",\"snapshot_id\":\"abc\"}'\n"
	if err := os.WriteFile(program, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KEPT", "kept")
	t.Setenv("TASKTO_REMOVALS_LOG_DIR", "")
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in for restic is a shell script")
	}
	if _, err := (Restic{Path: program, Taskto: "taskto", DataDir: dir, RemovalsLogDir: "/removals"}).Backup(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(seen); err != nil || string(got) != "/removals|kept" {
		t.Fatalf("the backup was given %q, %v", got, err)
	}
}

func TestABackupThatSavedTheDataButNotTheRemovalsLogIsIncompleteAndNotAFailure(t *testing.T) {
	s, clock, runner := newTestScheduler(t, at("2026-01-02T03:15:00Z"))
	record := func(problem string) func() {
		return func() {
			if err := WriteWarnings(s.DataDir, Warnings{Created: clock.now().Add(time.Second), RemovalsLogProblem: problem}); err != nil {
				t.Fatal(err)
			}
		}
	}
	runner.onBackup = record("removals_log_missing")
	st, err := s.Attempt(context.Background())
	if err != nil || st.LastSuccess.IsZero() || st.LastSnapshot == "" || st.Failures != 0 {
		t.Fatalf("status %+v, %v; want the data counted as saved", st, err)
	}
	if got := readStatus(t, s.DataDir); got.RemovalsLogProblem != "removals_log_missing" || got.Health(clock.now()) != HealthIncomplete {
		t.Fatalf("status %+v is %s, want %s", got, got.Health(clock.now()), HealthIncomplete)
	}
	if late := readStatus(t, s.DataDir); late.Health(late.DueBy.Add(time.Second)) != HealthLate {
		t.Fatal("a late backup hides behind the missing log")
	}

	clock.t = clock.t.Add(24 * time.Hour)
	runner.failing = 1
	if _, err := s.Attempt(context.Background()); err == nil {
		t.Fatal("the failing backup succeeded")
	}
	if got := readStatus(t, s.DataDir); got.RemovalsLogProblem == "" || got.Health(clock.now()) != HealthFailing {
		t.Fatalf("after a failure: %+v is %s", got, got.Health(clock.now()))
	}

	runner.onBackup = record("")
	clock.t = clock.t.Add(time.Hour)
	if _, err := s.Attempt(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := readStatus(t, s.DataDir); got.RemovalsLogProblem != "" || got.Health(clock.now()) != HealthOK {
		t.Fatalf("after a whole backup: %+v is %s", got, got.Health(clock.now()))
	}
}

func TestTheStatusTakesOnlyACodeAsTheRemovalsLogsProblem(t *testing.T) {
	dir := t.TempDir()
	if err := WriteWarnings(dir, Warnings{Created: time.Now(), RemovalsLogProblem: "open /removals-log: <b>x</b>"}); err != nil {
		t.Fatal(err)
	}
	if w, ok := readWarnings(dir); !ok || w.RemovalsLogProblem != removalsUnknown {
		t.Fatalf("read %+v, %v; want %s", w, ok, removalsUnknown)
	}
}
