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
	"strings"
	"testing"
	"time"
)

func passingUnreachable() UnreachableRepository {
	return UnreachableRepository{
		Nights: faultNights, FailedNights: faultNights, DueByAsDocumented: true,
		HealthAfterFailure: healthFailing, HealthBeforeDueBy: healthFailing,
		HealthAfterDueBy: healthLate, HTTPAfterDueBy: 503, HealthAfterNights: healthLate, HTTPAfterNights: 503,
		LastSuccessKept: true, ErrorRecorded: true,
	}
}

func passingDiskFull() DiskFull {
	return DiskFull{
		AttemptFailed: true, LastSuccessKept: true, ErrorRecorded: true, SnapshotsUnchanged: true,
		HealthAfter: healthFailing, PartialRefused: true, PartialLeftNoDatabase: true, FileTargetLeftNothing: true,
	}
}

func TestEachCheckOfAnUnreachableRepositoryHasItsOwnCode(t *testing.T) {
	if got := unreachableResult(passingUnreachable()); got != resultPass {
		t.Fatalf("passing run: %q", got)
	}
	for _, tc := range []struct {
		change func(*UnreachableRepository)
		want   string
	}{
		{func(u *UnreachableRepository) { u.DueByAsDocumented = false }, "due_by_not_documented"},
		{func(u *UnreachableRepository) { u.HealthAfterFailure = "ok" }, "not_failing_after_failure"},
		{func(u *UnreachableRepository) { u.HealthBeforeDueBy = healthLate }, "not_failing_before_due_by"},
		{func(u *UnreachableRepository) { u.HealthAfterDueBy = healthFailing }, "not_late_at_due_by"},
		{func(u *UnreachableRepository) { u.HTTPAfterDueBy = 200 }, "not_late_at_due_by"},
		{func(u *UnreachableRepository) { u.FailedNights = 2 }, "night_not_failed"},
		{func(u *UnreachableRepository) { u.LastSuccessKept = false }, "success_lost"},
		{func(u *UnreachableRepository) { u.ErrorRecorded = false }, "error_not_recorded"},
		{func(u *UnreachableRepository) { u.HealthAfterNights = "ok" }, "not_late_after_nights"},
		{func(u *UnreachableRepository) { u.HTTPAfterNights = 200 }, "not_late_after_nights"},
	} {
		u := passingUnreachable()
		tc.change(&u)
		if got := unreachableResult(u); got != tc.want {
			t.Errorf("want %q, got %q for %+v", tc.want, got, u)
		}
	}
}

func TestEachCheckOfAFullDiskHasItsOwnCode(t *testing.T) {
	if got := diskFullResult(passingDiskFull()); got != resultPass {
		t.Fatalf("passing run: %q", got)
	}
	for _, tc := range []struct {
		change func(*DiskFull)
		want   string
	}{
		{func(d *DiskFull) { d.AttemptFailed = false }, "attempt_succeeded"},
		{func(d *DiskFull) { d.LastSuccessKept = false }, "success_replaced"},
		{func(d *DiskFull) { d.ErrorRecorded = false }, "error_not_recorded"},
		{func(d *DiskFull) { d.SnapshotsUnchanged = false }, "snapshot_added"},
		{func(d *DiskFull) { d.HealthAfter = "ok" }, "health_not_failing"},
		{func(d *DiskFull) { d.PartialRefused = false }, "partial_accepted"},
		{func(d *DiskFull) { d.PartialLeftNoDatabase = false }, "partial_left_database"},
		{func(d *DiskFull) { d.FileTargetLeftNothing = false }, "partial_file_left"},
	} {
		d := passingDiskFull()
		tc.change(&d)
		if got := diskFullResult(d); got != tc.want {
			t.Errorf("want %q, got %q for %+v", tc.want, got, d)
		}
	}
}

func TestOnlyAFailedFaultFailsTheRun(t *testing.T) {
	if faultVerdicts(nil) != nil {
		t.Fatal("no faults, some verdicts")
	}
	for _, tc := range []struct {
		name   string
		faults FaultResults
		want   []string
	}{
		{"both pass", FaultResults{Unreachable: &UnreachableRepository{Result: resultPass}, DiskFull: &DiskFull{Result: resultPass}}, nil},
		{"unsupported is not a failure", FaultResults{DiskFull: &DiskFull{Result: resultUnsupported}}, nil},
		{"both fail", FaultResults{Unreachable: &UnreachableRepository{Result: "success_lost"}, DiskFull: &DiskFull{Result: "partial_accepted"}},
			[]string{"f5_unreachable_success_lost", "f5_disk_full_partial_accepted"}},
		{"a limit that did not bite is a failure to inject", FaultResults{DiskFull: &DiskFull{Result: resultLimitMissed}}, []string{"f5_disk_full_limit_not_reached"}},
		{"baseline", FaultResults{Unreachable: &UnreachableRepository{Result: resultBaseline}}, []string{"f5_unreachable_baseline_failed"}},
	} {
		if got := faultVerdicts(&tc.faults); !slices.Equal(got, tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestTheDocumentedDueByIsTheNextNightPlusTheRetriesAndAnHour(t *testing.T) {
	at := func(s string) time.Time {
		parsed, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return parsed
	}
	for _, tc := range []struct {
		name   string
		status backupStatus
		want   time.Time
		known  bool
	}{
		{"after the night's time", backupStatus{At: "03:15", Retries: 6, RetryEverySeconds: 3600, LastSuccess: at("2026-03-10T03:16:40Z")}, at("2026-03-11T10:15:00Z"), true},
		{"before the night's time belongs to the night before", backupStatus{At: "03:15", Retries: 6, RetryEverySeconds: 3600, LastSuccess: at("2026-03-10T02:00:00Z")}, at("2026-03-10T10:15:00Z"), true},
		{"no retries", backupStatus{At: "00:00", LastSuccess: at("2026-03-10T12:00:00Z")}, at("2026-03-11T01:00:00Z"), true},
		{"no success", backupStatus{At: "03:15"}, time.Time{}, false},
		{"unreadable time of day", backupStatus{At: "late", LastSuccess: at("2026-03-10T12:00:00Z")}, time.Time{}, false},
	} {
		got, known := documentedDueBy(tc.status)
		if known != tc.known || !got.Equal(tc.want) {
			t.Errorf("%s: %v %v, want %v %v", tc.name, got, known, tc.want, tc.known)
		}
	}
}

func TestShiftingTheStatusMovesEveryTimeAndKeepsTheRest(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, statusDirectory), 0o700); err != nil {
		t.Fatal(err)
	}
	raw := `{"at":"03:15","retries":6,"last_success":"2026-03-10T03:16:40.123456789Z","last_success_started":"2026-03-10T03:15:00Z","last_bytes":9007199254740991,"failures":2,` +
		`"last_error":"x","due_by":"2026-03-11T10:15:00Z","night":"0001-01-01T00:00:00Z","last_snapshot":"abc"}`
	path := filepath.Join(dir, statusDirectory, statusFile)
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := shiftStatus(dir, 48*time.Hour); err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	data, _ := os.ReadFile(path)
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if got["last_success"] != "2026-03-08T03:16:40.123456789Z" || got["due_by"] != "2026-03-09T10:15:00Z" {
		t.Fatalf("times %v %v", got["last_success"], got["due_by"])
	}
	if got["last_success_started"] != "2026-03-08T03:15:00Z" {
		t.Fatalf("the last success's start %v", got["last_success_started"])
	}
	if got["night"] != "0001-01-01T00:00:00Z" {
		t.Fatalf("an unset time moved: %v", got["night"])
	}
	if !strings.Contains(string(data), `"last_bytes":9007199254740991`) || got["failures"] != float64(2) || got["last_snapshot"] != "abc" {
		t.Fatalf("a field changed: %s", data)
	}
	entries, _ := os.ReadDir(filepath.Join(dir, statusDirectory))
	if len(entries) != 1 {
		t.Fatalf("leftovers: %v", entries)
	}
	if err := shiftStatus(t.TempDir(), time.Hour); err == nil {
		t.Fatal("a missing status was shifted")
	}
}

func TestTheFileSizeLimitStopsAWriteAndAnUnsettableLimitIsTold(t *testing.T) {
	file := filepath.Join(t.TempDir(), "big")
	name, args := limitedCommand(8, "dd", "if=/dev/zero", "of="+file, "bs=1024", "count=512")
	if err := exec.Command(name, args...).Run(); err == nil {
		t.Fatal("512 KiB were written under a limit of 8 blocks")
	}
	if info, err := os.Stat(file); err != nil || info.Size() > 8*1024 {
		t.Fatalf("stat %v %v", info, err)
	}
	name, args = limitedCommand(-1, "true")
	err := exec.Command(name, args...).Run()
	if !limitRefused(err) {
		t.Fatalf("err %v", err)
	}
	if limitRefused(errors.New("other")) || limitRefused(nil) {
		t.Fatal("not an exit of the limit")
	}
}

func TestOnlyTheClosedHealthCodesReachTheResults(t *testing.T) {
	for _, code := range []string{"none", "pending", "ok", "incomplete", "failing", "late", "unknown"} {
		if closedHealth(code) != code {
			t.Errorf("%s changed", code)
		}
	}
	if closedHealth("/home/someone/repo") != "other" {
		t.Fatal("free text passed")
	}
}

const fakeResticMiniRepository = `#!/bin/sh
echo "$RESTIC_REPOSITORY" >> '%CALLS%'
repo="$RESTIC_REPOSITORY"
case "$1" in
version) echo 'restic 0.0.0';;
init) mkdir -p "$repo/snaps" && : > "$repo/config";;
cat) [ -f "$repo/config" ] || { echo "Fatal: unable to open config file" >&2; exit 1; };;
snapshots)
	printf '['
	sep=
	for f in "$repo"/snaps/*; do
		[ -f "$f" ] || continue
		printf '%s{"id":"%s"}' "$sep" "$(basename "$f")"
		sep=,
	done
	echo ']';;
backup)
	while [ "$1" != -- ]; do shift; done
	shift
	tmp="$repo/tmp.$$"
	if ! "$@" > "$tmp"; then rm -f "$tmp"; echo "Fatal: the command failed" >&2; exit 1; fi
	n=$(ls "$repo/snaps" | wc -l | tr -d ' ')
	mv "$tmp" "$repo/snaps/s$n"
	echo "{\"message_type\":\"summary\",\"snapshot_id\":\"s$n\",\"total_duration\":0.5,\"total_bytes_processed\":1,\"data_added\":1}";;
esac
`

func TestFaultsAgainstTheRealServerAndAMiniatureRepository(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and starts the server")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go isn't installed")
	}
	bin := filepath.Join(t.TempDir(), "taskto")
	if out, err := exec.Command("go", "build", "-o", bin, "../../cmd/taskto").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	restic := filepath.Join(dir, "restic")
	if err := os.WriteFile(restic, []byte(strings.ReplaceAll(fakeResticMiniRepository, "%CALLS%", calls)), 0o700); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	named := filepath.Join(t.TempDir(), "named-repository")
	run := &recoveryRun{cfg: RecoveryConfig{Bin: bin, ReadyTimeout: time.Minute, Repo: named, RepoPasswordFile: "/pw"}, log: io.Discard, root: root, restic: restic, bareEnv: bareEnvironment(root)}
	run.resticEnv = append(slices.Clone(run.bareEnv), "RESTIC_REPOSITORY="+named, "RESTIC_PASSWORD_FILE=/pw")
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if deadline, ok := t.Deadline(); ok {
		var cancelDeadline context.CancelFunc
		ctx, cancelDeadline = context.WithDeadline(ctx, deadline.Add(-20*time.Second))
		t.Cleanup(cancelDeadline)
	}
	results := &RecoveryResults{Failures: []string{}}
	if err := run.injectFaults(ctx, results); err != nil {
		t.Fatalf("%v\n%+v", err, results.Faults)
	}
	if len(results.Failures) != 0 {
		t.Fatalf("failures %v: %+v %+v", results.Failures, results.Faults.Unreachable, results.Faults.DiskFull)
	}
	if u := results.Faults.Unreachable; u.Result != resultPass || u.FailedNights != faultNights || u.HTTPAfterNights != 503 {
		t.Fatalf("unreachable %+v", u)
	}
	if d := results.Faults.DiskFull; d.Result != resultPass || !d.AttemptFailed || !d.PartialRefused {
		t.Fatalf("disk full %+v", d)
	}
	raw, err := os.ReadFile(calls)
	if err != nil {
		t.Fatal(err)
	}
	for _, repo := range strings.Fields(string(raw)) {
		if repo == named || !strings.HasPrefix(repo, root) {
			t.Fatalf("restic was pointed at %q", repo)
		}
	}
	encoded, err := json.Marshal(results.Faults)
	if err != nil {
		t.Fatal(err)
	}
	for _, free := range []string{root, "faults", "Fatal", "/"} {
		if strings.Contains(string(encoded), free) {
			t.Fatalf("%q reached the results: %s", free, encoded)
		}
	}
}
