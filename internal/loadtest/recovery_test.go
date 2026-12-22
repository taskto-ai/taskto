//go:build unix

package loadtest

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

func fakeRestic(t *testing.T, snapshots string) (program, calls string) {
	t.Helper()
	dir := t.TempDir()
	calls = filepath.Join(dir, "calls")
	program = filepath.Join(dir, "restic")
	script := "#!/bin/sh\necho \"$*\" >> '" + calls + "'\ncase \"$1\" in\nversion) echo 'restic 0.0.0';;\nsnapshots) echo '" + snapshots + "';;\nesac\n"
	if err := os.WriteFile(program, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return program, calls
}

func recoveryRunWith(t *testing.T, restic string, cfg RecoveryConfig) *recoveryRun {
	t.Helper()
	root := t.TempDir()
	return &recoveryRun{cfg: cfg, log: io.Discard, root: root, restic: restic, bareEnv: bareEnvironment(root)}
}

func fakeBackupBinary(t *testing.T, failures int, message string) (program, count string) {
	t.Helper()
	dir := t.TempDir()
	count = filepath.Join(dir, "count")
	program = filepath.Join(dir, "taskto")
	script := "#!/bin/sh\nfor a in \"$@\"; do last=\"$prev\"; prev=\"$a\"; if [ \"$last\" = -data-dir ]; then data=\"$a\"; fi; done\n" +
		"n=$(cat '" + count + "' 2>/dev/null || echo 0)\nn=$((n+1))\necho $n > '" + count + "'\n" +
		"if [ $n -le " + strconv.Itoa(failures) + " ]; then echo '" + message + "' >&2; exit 1; fi\n" +
		"mkdir -p \"$data/backup-schedule\"\necho '{\"last_snapshot\":\"snap\"}' > \"$data/backup-schedule/status.json\"\n"
	if err := os.WriteFile(program, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return program, count
}

func backupAttemptsOf(t *testing.T, count string) int {
	t.Helper()
	raw, err := os.ReadFile(count)
	if err != nil {
		t.Fatal(err)
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestABackupIsRetriedOnlyWhenAFileChangedWhileItWasBackedUp(t *testing.T) {
	cases := []struct {
		name         string
		failures     int
		message      string
		wantAttempts int
		wantChanged  bool
		wantErr      bool
	}{
		{"changed twice, then saved", 2, "x.git changed while it was backed up: try again", 3, false, false},
		{"changed every time", 99, "x.git changed while it was backed up: try again", backupTries, true, true},
		{"another error is not retried", 99, "the repository is locked", 1, false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bin, count := fakeBackupBinary(t, tc.failures, tc.message)
			r := recoveryRunWith(t, "restic", RecoveryConfig{Bin: bin})
			st, tries, err := r.backupRetrying(context.Background(), t.TempDir(), func() {})
			if (err != nil) != tc.wantErr || errors.Is(err, errBackupChanged) != tc.wantChanged {
				t.Fatalf("err %v", err)
			}
			if tries.Count != tc.wantAttempts || backupAttemptsOf(t, count) != tc.wantAttempts {
				t.Fatalf("attempts %+v, ran %d, want %d", tries, backupAttemptsOf(t, count), tc.wantAttempts)
			}
			if !tc.wantErr && st.LastSnapshot != "snap" {
				t.Fatalf("status %+v", st)
			}
		})
	}
}

func TestEveryFailedStepOfTheRestoredBackupFailsTheRun(t *testing.T) {
	steps := func(failed ...string) *Recovery {
		rec := &Recovery{Steps: map[string]string{"integrity": "pass", "row_counts": "pass", "repositories": "pass", "large_objects": "pass"}}
		for _, code := range failed {
			rec.Steps[code] = "fail"
		}
		return rec
	}
	for _, tc := range []struct {
		name     string
		rec      *Recovery
		failures []string
	}{
		{"all pass", withVerified(steps(), true), nil},
		{"integrity", withVerified(steps("integrity"), false), []string{"f4_step_failed_integrity"}},
		{"row counts", withVerified(steps("row_counts"), false), []string{"f4_step_failed_row_counts"}},
		{"sealed values unreadable", withVerified(&Recovery{Steps: map[string]string{"sealed_values": "unreadable"}}, false), []string{"f4_step_failed_sealed_values"}},
		{"git steps", withVerified(steps("repositories", "large_objects"), false), []string{"f4_step_failed_large_objects", "f4_step_failed_repositories"}},
		{"git step and integrity", withVerified(steps("repositories", "integrity"), false), []string{"f4_step_failed_integrity", "f4_step_failed_repositories"}},
		{"not verified with no failed step", withVerified(steps(), false), []string{"f4_not_verified"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			failures := stepVerdicts("f4", tc.rec)
			if !slices.Equal(failures, tc.failures) {
				t.Fatalf("failures %v", failures)
			}
		})
	}
	if failures := stepVerdicts("f4", nil); failures != nil {
		t.Fatal("no recovery, some verdicts")
	}
}

func withVerified(rec *Recovery, verified bool) *Recovery {
	rec.Verified = verified
	return rec
}

func TestTheRPOCheckNeedsAWriterThatKeptWritingAcrossTheBackup(t *testing.T) {
	good := RPOResult{AckedBeforeBackup: 10, AckedAtKill: 40, Restored: 30, GitRestored: 30, WithinBound: true}
	for _, tc := range []struct {
		name            string
		change          func(*RPOResult)
		failures, finds []string
	}{
		{"healthy", func(*RPOResult) {}, nil, nil},
		{"nothing acknowledged before the backup", func(p *RPOResult) { p.AckedBeforeBackup, p.Restored = 0, 0 }, []string{"f3_writer_stopped"}, []string(nil)},
		{"no growth after the backup started", func(p *RPOResult) { p.AckedAtKill = p.AckedBeforeBackup }, []string{"f3_writer_stopped"}, nil},
		{"loss beyond the backup", func(p *RPOResult) { p.WithinBound = false }, []string{"f3_loss_beyond_last_backup"}, nil},
		{"document counter behind", func(p *RPOResult) { p.GitRestored = 3 }, nil, []string{"f3_document_counter_behind"}},
		{"document counter unreadable", func(p *RPOResult) { p.GitRestored = -1 }, nil, []string{"f3_document_counter_behind"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := good
			tc.change(&p)
			failures, finds := rpoVerdicts(&p)
			if !slices.Equal(failures, tc.failures) || !slices.Equal(finds, tc.finds) {
				t.Fatalf("failures %v, findings %v", failures, finds)
			}
		})
	}
}

func TestARemovalThatCameBackWithTheRestoreFailsTheRun(t *testing.T) {
	if failures := removalVerdicts(&RemovalReplay{StayedRemoved: true}); failures != nil {
		t.Fatalf("failures %v", failures)
	}
	if failures := removalVerdicts(&RemovalReplay{}); !slices.Equal(failures, []string{"f4_removal_came_back"}) {
		t.Fatalf("failures %v", failures)
	}
}

func TestEveryRestoreIsGivenACopyOfTheLiveServersRemovalsLog(t *testing.T) {
	dir := t.TempDir()
	seen := filepath.Join(dir, "seen")
	bin := filepath.Join(dir, "taskto")
	script := "#!/bin/sh\nwhile [ $# -gt 0 ]; do if [ \"$1\" = -removals-log-dir ]; then cat \"$2/removals.log\" > '" + seen + "'; fi; shift; done\nexit 1\n"
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	run := recoveryRunWith(t, "", RecoveryConfig{Bin: bin})
	if _, _, err := run.restore(context.Background(), filepath.Join(run.root, "first"), "archive.tar"); err == nil || !strings.Contains(err.Error(), "removals log") {
		t.Fatalf("a restore with no server's log ran: %v", err)
	}
	run.liveLog = filepath.Join(run.root, "a", "removals-log")
	if err := os.MkdirAll(run.liveLog, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(run.liveLog, "removals.log"), []byte("the live log\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := run.restore(context.Background(), filepath.Join(run.root, "second"), "archive.tar"); err == nil {
		t.Fatal("the fake restore succeeded")
	}
	if got, err := os.ReadFile(seen); err != nil || string(got) != "the live log\n" {
		t.Fatalf("the restore saw %q, %v", got, err)
	}
	copied := filepath.Join(run.root, "second", "removals-log", "removals.log")
	if err := os.WriteFile(copied, []byte("the restored server's\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if live, _ := os.ReadFile(filepath.Join(run.liveLog, "removals.log")); string(live) != "the live log\n" {
		t.Fatalf("the restored copy is the live log: %q", live)
	}
	opts := serverOptions(bin, filepath.Join(run.root, "second"))
	if !slices.Equal(opts.Flags, []string{"-removals-log-dir", filepath.Join(run.root, "second", "removals-log")}) {
		t.Fatalf("the restored server's flags %v", opts.Flags)
	}
}

func TestOnlyAnExitedRestoreWithAFailedReportCountsAsARefusal(t *testing.T) {
	exited := exec.Command("sh", "-c", "exit 3").Run()
	var exit *exec.ExitError
	if !errors.As(exited, &exit) {
		t.Fatalf("err %v", exited)
	}
	failedExtract := verifyReport{Steps: []struct {
		Code       string `json:"code"`
		Result     string `json:"result"`
		DurationMS int64  `json:"duration_ms"`
	}{{Code: "extract", Result: "fail"}}}
	for _, tc := range []struct {
		name string
		rep  verifyReport
		err  error
		want bool
	}{
		{"exit status and no ok report", verifyReport{}, exited, true},
		{"exit status but an ok report", verifyReport{OK: true}, exited, false},
		{"missing binary", verifyReport{}, &exec.Error{Name: "taskto", Err: exec.ErrNotFound}, false},
		{"directory not made", verifyReport{}, os.ErrPermission, false},
		{"no error and no report", verifyReport{}, nil, false},
		{"extract step failed", failedExtract, nil, true},
	} {
		if got := refusedRestore(tc.rep, tc.err); got != tc.want {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestPlanBulkFollowsTheMixAndTheSeed(t *testing.T) {
	target := int64(300 << 20)
	tasks := planBulk(target, 5)
	sums := map[string]int64{}
	for _, task := range tasks {
		sums[task.kind] += int64(task.size)
	}
	for _, share := range bulkShares {
		want := int64(float64(target) * share.share)
		if got := sums[share.kind]; got != want {
			t.Errorf("%s: %d bytes, want %d", share.kind, got, want)
		}
	}
	again := planBulk(target, 5)
	if len(again) != len(tasks) || again[len(again)/2] != tasks[len(tasks)/2] {
		t.Fatal("the same seed gave another plan")
	}
	if len(planBulk(0, 5)) != 0 {
		t.Fatal("no data wanted, some planned")
	}
}

func TestRecoveryConfigPairsTheRepositoryWithItsPassword(t *testing.T) {
	good := RecoveryConfig{Clients: 1}
	if err := good.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []RecoveryConfig{
		{Clients: 1, Repo: "/somewhere"},
		{Clients: 1, RepoPasswordFile: "/pw"},
		{Clients: 0},
		{Clients: 1, DataBytes: -1},
		{Clients: 1, Commit: "../etc"},
	} {
		if bad.Validate() == nil {
			t.Errorf("%+v was accepted", bad)
		}
	}
}

func TestRecoverySkipsWithAClearLineWhenResticIsMissing(t *testing.T) {
	var log strings.Builder
	out := filepath.Join(t.TempDir(), "results.json")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if deadline, ok := t.Deadline(); ok {
		var cancelDeadline context.CancelFunc
		ctx, cancelDeadline = context.WithDeadline(ctx, deadline.Add(-20*time.Second))
		t.Cleanup(cancelDeadline)
	}
	results, err := RunRecovery(ctx, RecoveryConfig{Restic: "no-such-restic-program", Clients: 1, Out: out}, &log)
	if err != nil || results.Skipped != "restic_missing" || !strings.Contains(log.String(), "restic is not installed") {
		t.Fatalf("err %v, results %+v, log %q", err, results, log.String())
	}
	if _, err := os.Stat(out); err != nil {
		t.Fatal(err)
	}
}

func TestANamedRepositoryWithSnapshotsIsRefusedAndNeverChanged(t *testing.T) {
	restic, calls := fakeRestic(t, `[{"id":"abc"}]`)
	r := recoveryRunWith(t, restic, RecoveryConfig{Repo: "/named", RepoPasswordFile: "/pw"})
	if err := r.prepareRepo(context.Background(), &RecoveryResults{}); err == nil || !strings.Contains(err.Error(), "already holds snapshots") {
		t.Fatalf("err %v", err)
	}
	raw, _ := os.ReadFile(calls)
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		if verb := strings.Fields(line)[0]; verb != "version" && verb != "snapshots" {
			t.Fatalf("the named repository was sent %q", line)
		}
	}
}

func TestRestoreAndServerEnvironmentsHoldNoSecretOfTheHost(t *testing.T) {
	t.Setenv("RESTIC_PASSWORD", "from-the-host")
	t.Setenv("TASKTO_SERVER_KEY", "from-the-host")
	t.Setenv("OPENAI_API_KEY", "from-the-host")
	env := bareEnvironment("/home")
	if len(env) != 2 || !strings.HasPrefix(env[0], "PATH=") || env[1] != "HOME=/home" {
		t.Fatalf("env %v", env)
	}
}

func TestRecoveryAgainstTheRealServerAndRestic(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and starts the server")
	}
	for _, tool := range []string{"go", "restic"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("%s isn't installed", tool)
		}
	}
	bin := filepath.Join(t.TempDir(), "taskto")
	if out, err := exec.Command("go", "build", "-o", bin, "../../cmd/taskto").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	out := filepath.Join(t.TempDir(), "results.json")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if deadline, ok := t.Deadline(); ok {
		var cancelDeadline context.CancelFunc
		ctx, cancelDeadline = context.WithDeadline(ctx, deadline.Add(-20*time.Second))
		t.Cleanup(cancelDeadline)
	}
	results, err := RunRecovery(ctx, RecoveryConfig{
		Bin: bin, DataBytes: 6 << 20, Seed: 3, Clients: 2, Duration: 300 * time.Millisecond, RPOTail: 500 * time.Millisecond,
		ReadyTimeout: time.Minute, Out: out,
	}, os.Stderr)
	if err != nil {
		t.Fatalf("%v\n%+v", err, results)
	}
	if results.Data == nil || results.Data.LargeFiles == 0 || results.Data.Documents == 0 || results.Data.Cards == 0 {
		t.Fatalf("data %+v", results.Data)
	}
	if results.Backup.ArchiveBytes == nil || results.Backup.WallMS <= 0 || results.Backup.Baseline.Ops["read"].Count == 0 {
		t.Fatalf("backup %+v", results.Backup)
	}
	for name, rec := range map[string]*Recovery{"f2": results.Restore, "f4": results.RTO} {
		if rec.Steps["integrity"] != "pass" || rec.Steps["row_counts"] != "pass" || rec.Steps["removals_log"] != "pass" || rec.TotalMS < rec.HealthyMS || rec.HealthyMS < rec.VerifiedMS {
			t.Errorf("%s: %+v", name, rec)
		}
	}
	if !results.Restore.Verified {
		t.Errorf("the quiet snapshot did not verify: %+v", results.Restore)
	}
	if !results.RTO.Verified {
		t.Errorf("the snapshot taken under writes did not verify: %+v", results.RTO)
	}
	if exit := results.RPO.WriterExit; (exit != writerCancelled && exit != writerKilled) || results.Backup.LoadedLastAttemptMS <= 0 || results.Backup.LoadedWallMS < results.Backup.LoadedLastAttemptMS {
		t.Errorf("writer %q, backup %+v", results.RPO.WriterExit, results.Backup)
	}
	if results.RPO.AckedBeforeBackup == 0 || !results.RPO.WithinBound || results.RPO.Restored < results.RPO.AckedBeforeBackup {
		t.Fatalf("rpo %+v", results.RPO)
	}
	if results.Removal == nil || !results.Removal.StayedRemoved {
		t.Fatalf("a member removed after the backup came back with the restore: %+v", results.Removal)
	}
	if g := results.Guards; !g.TruncatedRefused || !g.TruncatedLeftNoDatabase || !g.NonEmptyRefused || !g.NonEmptyUntouched {
		t.Fatalf("guards %+v", g)
	}
	if len(results.Failures) != 0 {
		t.Fatalf("failures %v", results.Failures)
	}
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	var decoded RecoveryResults
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	for _, free := range []string{"@", "load.invalid", os.TempDir(), "taskto-recovery"} {
		if strings.Contains(string(raw), free) {
			t.Fatalf("%q reached the results", free)
		}
	}
}
