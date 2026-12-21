//go:build unix

package loadtest

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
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
	results, err := RunRecovery(context.Background(), RecoveryConfig{Restic: "no-such-restic-program", Clients: 1, Out: out}, &log)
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
	results, err := RunRecovery(context.Background(), RecoveryConfig{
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
		if rec.Steps["integrity"] != "pass" || rec.Steps["row_counts"] != "pass" || rec.TotalMS < rec.HealthyMS || rec.HealthyMS < rec.VerifiedMS {
			t.Errorf("%s: %+v", name, rec)
		}
	}
	if !results.Restore.Verified {
		t.Errorf("the quiet snapshot did not verify: %+v", results.Restore)
	}
	if !results.RTO.Verified && len(results.Findings) == 0 {
		t.Errorf("a snapshot taken under writes failed its verification and no finding says so: %+v", results.RTO)
	}
	if results.RPO.AckedBeforeBackup == 0 || !results.RPO.WithinBound || results.RPO.Restored < results.RPO.AckedBeforeBackup {
		t.Fatalf("rpo %+v", results.RPO)
	}
	if g := results.Guards; !g.TruncatedRefused || !g.NonEmptyRefused || !g.NonEmptyUntouched {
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
