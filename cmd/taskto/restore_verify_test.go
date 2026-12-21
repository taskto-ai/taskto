package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/backup"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/restoreverify"
	"taskto.ai/taskto/internal/serverkey"
)

func verifyDataDir(t *testing.T) string {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	d, err := db.Open(ctx, filepath.Join(dir, db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := dbtest.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	key, err := serverkey.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := key.Seal([]byte("synthetic-token"), []byte("scim-token\x001"))
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO users (email, name, password_hash) VALUES ('owner@example.com', 'Owner', 'x')`, nil},
		{`INSERT INTO workspaces (name) VALUES ('One')`, nil},
		{`INSERT INTO scim_tokens (workspace_id, token_id, sealed, created_at) VALUES (1, ?, ?, '2026-12-01T00:00:00Z')`, []any{strings.Repeat("b", 16), sealed}},
	} {
		if _, err := d.Exec(q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	return dir
}

func swapKey(t *testing.T, dir string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, serverkey.FileName), bytes.Repeat([]byte{9}, 32), 0o600); err != nil {
		t.Fatal(err)
	}
}

func archiveOfDir(t *testing.T, dir string) (archive string, env func(string) string) {
	t.Helper()
	archive = filepath.Join(t.TempDir(), "taskto.tar.gz")
	env = func(k string) string { return map[string]string{"TASKTO_DATA_DIR": dir}[k] }
	var stderr bytes.Buffer
	if err := runBackup(context.Background(), []string{archive}, env, nil, &stderr); err != nil {
		t.Fatalf("taskto backup: %v\n%s", err, &stderr)
	}
	return archive, env
}

func TestRestoreVerifyWritesAReportAndTimesEveryStep(t *testing.T) {
	archive, env := archiveOfDir(t, verifyDataDir(t))
	restored := filepath.Join(t.TempDir(), "restored")
	report := filepath.Join(t.TempDir(), "report.json")
	var stderr bytes.Buffer
	if err := runRestore(context.Background(), []string{"-without-removals-log", "-data-dir", restored, "-verify", "-report", report, archive}, env, nil, &stderr); err != nil {
		t.Fatalf("taskto restore -verify: %v\n%s", err, &stderr)
	}
	info, err := os.Stat(report)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("the report file = %v, %v; want owner-only", info, err)
	}
	raw, err := os.ReadFile(report)
	if err != nil {
		t.Fatal(err)
	}
	var rep restoreverify.Report
	if err := json.Unmarshal(raw, &rep); err != nil {
		t.Fatal(err)
	}
	if !rep.OK || len(rep.Steps) != len(restoreverify.Codes) {
		t.Fatalf("report %s", raw)
	}
	for _, code := range restoreverify.Codes {
		if !strings.Contains(stderr.String(), "verify "+string(code)+":") {
			t.Fatalf("no line for %s in\n%s", code, &stderr)
		}
	}
	if strings.Contains(string(raw), restored) {
		t.Fatalf("the report names the data directory: %s", raw)
	}
	if _, err := os.Stat(filepath.Join(restored, db.FileName)); err != nil {
		t.Fatalf("the restored data is gone: %v", err)
	}
}

func TestRestoreVerifyPrintsTheReportOnStandardErrorWithoutAFile(t *testing.T) {
	archive, env := archiveOfDir(t, verifyDataDir(t))
	var stderr bytes.Buffer
	if err := runRestore(context.Background(), []string{"-without-removals-log", "-data-dir", filepath.Join(t.TempDir(), "r"), "-verify", archive}, env, nil, &stderr); err != nil {
		t.Fatalf("%v\n%s", err, &stderr)
	}
	if !strings.Contains(stderr.String(), `"format": 1`) || !strings.Contains(stderr.String(), `"steps"`) {
		t.Fatalf("no JSON report in\n%s", &stderr)
	}
}

func TestRestoreVerifyWithAnotherKeyFailsOnlyWhenSealedValuesAreRequired(t *testing.T) {
	dir := verifyDataDir(t)
	swapKey(t, dir)
	archive, env := archiveOfDir(t, dir)
	var stderr bytes.Buffer
	if err := runRestore(context.Background(), []string{"-without-removals-log", "-data-dir", filepath.Join(t.TempDir(), "a"), "-verify", archive}, env, nil, &stderr); err != nil {
		t.Fatalf("restore -verify with another key = %v, want success\n%s", err, &stderr)
	}
	if !strings.Contains(stderr.String(), "do not open with the restored server.key") {
		t.Fatalf("the unreadable values were not said:\n%s", &stderr)
	}
	stderr.Reset()
	required := filepath.Join(t.TempDir(), "b")
	report := filepath.Join(t.TempDir(), "report.json")
	err := runRestore(context.Background(), []string{"-without-removals-log", "-data-dir", required, "-verify", "-require-sealed", "-report", report, archive}, env, nil, &stderr)
	if err == nil {
		t.Fatalf("restore -verify -require-sealed with another key succeeded\n%s", &stderr)
	}
	if _, statErr := os.Stat(report); statErr != nil {
		t.Fatalf("the report was not written for a failed verification: %v", statErr)
	}
	if _, statErr := os.Stat(filepath.Join(required, db.FileName)); statErr != nil {
		t.Fatalf("the restored data was removed after a failed verification: %v", statErr)
	}
}

func TestRestoreVerifyFlagsNeedVerifyAndARealSample(t *testing.T) {
	archive, env := archiveOfDir(t, verifyDataDir(t))
	for _, args := range [][]string{
		{"-report", filepath.Join(t.TempDir(), "r.json")},
		{"-sample", "5"},
		{"-require-sealed"},
		{"-verify", "-sample", "0"},
	} {
		restored := filepath.Join(t.TempDir(), "restored")
		var stderr bytes.Buffer
		full := append([]string{"-data-dir", restored}, append(args, archive)...)
		if err := runRestore(context.Background(), full, env, nil, &stderr); err == nil {
			t.Fatalf("restore %v succeeded", args)
		}
		if _, err := os.Stat(restored); err == nil {
			t.Fatalf("restore %v wrote the data directory", args)
		}
	}
}

func TestRestoreVerifyRefusesAnExistingReportAndANonEmptyDirectoryBeforeTouchingAnything(t *testing.T) {
	archive, env := archiveOfDir(t, verifyDataDir(t))
	report := filepath.Join(t.TempDir(), "report.json")
	if err := os.WriteFile(report, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	restored := filepath.Join(t.TempDir(), "restored")
	var stderr bytes.Buffer
	if err := runRestore(context.Background(), []string{"-without-removals-log", "-data-dir", restored, "-verify", "-report", report, archive}, env, nil, &stderr); err == nil {
		t.Fatal("restore over an existing report succeeded")
	}
	if got, _ := os.ReadFile(report); string(got) != "keep" {
		t.Fatalf("the existing report was changed: %q", got)
	}
	if _, err := os.Stat(restored); err == nil {
		t.Fatal("the data directory was written")
	}

	busy := t.TempDir()
	if err := os.WriteFile(filepath.Join(busy, "x"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	fresh := filepath.Join(t.TempDir(), "fresh.json")
	if err := runRestore(context.Background(), []string{"-without-removals-log", "-data-dir", busy, "-verify", "-report", fresh, archive}, env, nil, &stderr); err == nil {
		t.Fatal("restore -verify into a directory with data succeeded")
	}
	if _, err := os.Stat(fresh); err == nil {
		t.Fatal("a report was written for a refused restore")
	}
}

func refusedBeforeRestoring(t *testing.T, restored, report string) {
	t.Helper()
	archive, env := archiveOfDir(t, verifyDataDir(t))
	var stderr bytes.Buffer
	err := runRestore(context.Background(), []string{"-without-removals-log", "-data-dir", restored, "-verify", "-report", report, archive}, env, nil, &stderr)
	if err == nil {
		t.Fatalf("restore -verify -report %s succeeded\n%s", report, &stderr)
	}
	if _, statErr := os.Stat(filepath.Join(restored, db.FileName)); statErr == nil {
		t.Fatalf("restore -verify -report %s restored before refusing: %v", report, err)
	}
}

func TestRestoreVerifyRefusesAReportInAMissingDirectoryBeforeRestoring(t *testing.T) {
	restored := filepath.Join(t.TempDir(), "restored")
	refusedBeforeRestoring(t, restored, filepath.Join(t.TempDir(), "missing", "report.json"))
}

func TestRestoreVerifyRefusesAReportThatIsASymlink(t *testing.T) {
	base := t.TempDir()
	target := filepath.Join(base, "target.json")
	if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link.json")
	if err := os.Symlink(target, link); err != nil {
		t.Skipf("no symlinks: %v", err)
	}
	refusedBeforeRestoring(t, filepath.Join(t.TempDir(), "restored"), link)
	if got, _ := os.ReadFile(target); string(got) != "keep" {
		t.Fatalf("the link's target was changed: %q", got)
	}
	dangling := filepath.Join(base, "dangling.json")
	if err := os.Symlink(filepath.Join(base, "nowhere.json"), dangling); err != nil {
		t.Fatal(err)
	}
	refusedBeforeRestoring(t, filepath.Join(t.TempDir(), "restored2"), dangling)
	if _, err := os.Lstat(filepath.Join(base, "nowhere.json")); err == nil {
		t.Fatal("a report was created through a dangling link")
	}
}

func TestRestoreVerifyRefusesAReportInsideTheDataDirectory(t *testing.T) {
	restored := filepath.Join(t.TempDir(), "restored")
	if err := os.MkdirAll(filepath.Join(restored, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	refusedBeforeRestoring(t, restored, filepath.Join(restored, "report.json"))
	refusedBeforeRestoring(t, restored, filepath.Join(restored, "sub", "report.json"))
	if entries, _ := os.ReadDir(filepath.Join(restored, "sub")); len(entries) != 0 {
		t.Fatalf("a report was left in the data directory: %v", entries)
	}

	absent := filepath.Join(t.TempDir(), "absent")
	refusedBeforeRestoring(t, absent, filepath.Join(absent, "report.json"))

	outside := t.TempDir()
	through := filepath.Join(outside, "through")
	if err := os.Symlink(restored, through); err != nil {
		t.Skipf("no symlinks: %v", err)
	}
	refusedBeforeRestoring(t, restored, filepath.Join(through, "report.json"))
	if _, err := os.Lstat(filepath.Join(restored, "report.json")); err == nil {
		t.Fatal("a report was created in the data directory through a link")
	}
}

func TestRestoreVerifyStillPrintsTheStepsWhenTheReportCannotBeWritten(t *testing.T) {
	archive, _ := archiveOfDir(t, verifyDataDir(t))
	v := restoreverify.New(restoreverify.Options{})
	f, err := os.Open(archive)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := backup.RestoreWith(context.Background(), f, filepath.Join(t.TempDir(), "r"), v.Hook()); err != nil {
		t.Fatal(err)
	}
	closed, err := os.Create(filepath.Join(t.TempDir(), "report.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := closed.Close(); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	if err := reportVerify(v, closed, &stderr); err == nil {
		t.Fatal("a report that cannot be written reported success")
	}
	for _, code := range restoreverify.Codes[:len(restoreverify.Codes)-1] {
		if !strings.Contains(stderr.String(), "verify "+string(code)+":") {
			t.Fatalf("no line for %s in\n%s", code, &stderr)
		}
	}
}
