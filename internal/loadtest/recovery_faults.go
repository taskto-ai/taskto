package loadtest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"time"
)

const (
	faultNights        = 3
	faultRetries       = 6
	faultCheckWait     = time.Minute
	faultLimitBlocks   = 64
	limitUnavailable   = 97
	healthLate         = "late"
	healthFailing      = "failing"
	nightLength        = 24 * time.Hour
	boundaryMargin     = time.Minute
	statusDirectory    = "backup-schedule"
	statusFile         = "status.json"
	resultPass         = "pass"
	resultUnsupported  = "unsupported"
	resultBaseline     = "baseline_failed"
	resultStatus       = "status_unreadable"
	resultLimitMissed  = "limit_not_reached"
	partialArchiveName = "partial.tar"
)

type UnreachableRepository struct {
	Nights             int    `json:"nights"`
	FailedNights       int    `json:"failed_nights"`
	DueByAsDocumented  bool   `json:"due_by_as_documented"`
	HealthAfterFailure string `json:"health_after_first_failure"`
	HealthBeforeDueBy  string `json:"health_before_due_by"`
	HealthAfterDueBy   string `json:"health_after_due_by"`
	HTTPAfterDueBy     int    `json:"http_after_due_by"`
	HealthAfterNights  string `json:"health_after_nights"`
	HTTPAfterNights    int    `json:"http_after_nights"`
	LastSuccessKept    bool   `json:"last_success_kept"`
	ErrorRecorded      bool   `json:"error_recorded"`
	Result             string `json:"result"`
}

type DiskFull struct {
	AttemptFailed         bool   `json:"attempt_failed"`
	LastSuccessKept       bool   `json:"last_success_kept"`
	ErrorRecorded         bool   `json:"error_recorded"`
	SnapshotsUnchanged    bool   `json:"snapshots_unchanged"`
	HealthAfter           string `json:"health_after"`
	PartialRefused        bool   `json:"partial_archive_refused"`
	PartialLeftNoDatabase bool   `json:"partial_archive_left_no_database"`
	FileTargetLeftNothing bool   `json:"file_target_left_nothing"`
	Result                string `json:"result"`
}

type FaultResults struct {
	Unreachable *UnreachableRepository `json:"unreachable_repository,omitempty"`
	DiskFull    *DiskFull              `json:"disk_full,omitempty"`
}

func closedHealth(s string) string {
	switch s {
	case "none", "pending", "ok", "incomplete", "failing", "late", "unknown":
		return s
	}
	return "other"
}

func unreachableResult(u UnreachableRepository) string {
	switch {
	case !u.DueByAsDocumented:
		return "due_by_not_documented"
	case u.HealthAfterFailure != healthFailing:
		return "not_failing_after_failure"
	case u.HealthBeforeDueBy != healthFailing:
		return "not_failing_before_due_by"
	case u.HealthAfterDueBy != healthLate || u.HTTPAfterDueBy != http.StatusServiceUnavailable:
		return "not_late_at_due_by"
	case u.FailedNights != u.Nights:
		return "night_not_failed"
	case !u.LastSuccessKept:
		return "success_lost"
	case !u.ErrorRecorded:
		return "error_not_recorded"
	case u.HealthAfterNights != healthLate || u.HTTPAfterNights != http.StatusServiceUnavailable:
		return "not_late_after_nights"
	}
	return resultPass
}

func diskFullResult(d DiskFull) string {
	switch {
	case !d.AttemptFailed:
		return "attempt_succeeded"
	case !d.LastSuccessKept:
		return "success_replaced"
	case !d.ErrorRecorded:
		return "error_not_recorded"
	case !d.SnapshotsUnchanged:
		return "snapshot_added"
	case d.HealthAfter != healthFailing:
		return "health_not_failing"
	case !d.PartialRefused:
		return "partial_accepted"
	case !d.PartialLeftNoDatabase:
		return "partial_left_database"
	case !d.FileTargetLeftNothing:
		return "partial_file_left"
	}
	return resultPass
}

func faultVerdicts(f *FaultResults) (failures []string) {
	if f == nil {
		return nil
	}
	if f.Unreachable != nil && f.Unreachable.Result != resultPass {
		failures = append(failures, "f5_unreachable_"+f.Unreachable.Result)
	}
	if d := f.DiskFull; d != nil && d.Result != resultPass && d.Result != resultUnsupported {
		failures = append(failures, "f5_disk_full_"+d.Result)
	}
	return failures
}

func documentedDueBy(st backupStatus) (time.Time, bool) {
	at, err := time.Parse("15:04", st.At)
	if err != nil || st.LastSuccess.IsZero() {
		return time.Time{}, false
	}
	last := st.LastSuccess.UTC()
	night := time.Date(last.Year(), last.Month(), last.Day(), at.Hour(), at.Minute(), 0, 0, time.UTC)
	if night.After(last) {
		night = night.AddDate(0, 0, -1)
	}
	grace := time.Duration(st.Retries)*time.Duration(st.RetryEverySeconds)*time.Second + time.Hour
	return night.AddDate(0, 0, 1).Add(grace), true
}

var statusTimes = []string{"reported_at", "attempt_deadline", "last_success", "last_success_started", "last_attempt", "last_error_at", "night", "next_attempt", "due_by"}

func shiftStatus(dataDir string, back time.Duration) error {
	dir := filepath.Join(dataDir, statusDirectory)
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	current, err := root.Open(statusFile)
	if err != nil {
		return err
	}
	raw, err := io.ReadAll(io.LimitReader(current, 1<<20))
	if err = errors.Join(err, current.Close()); err != nil {
		return err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	for _, key := range statusTimes {
		value, ok := fields[key]
		if !ok {
			continue
		}
		var at time.Time
		if err := json.Unmarshal(value, &at); err != nil {
			return err
		}
		if at.IsZero() {
			continue
		}
		if fields[key], err = json.Marshal(at.Add(-back)); err != nil {
			return err
		}
	}
	out, err := json.Marshal(fields)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".shift-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(out); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(dir, statusFile))
}

type faultRun struct {
	*recoveryRun
	srv     *Server
	client  *Client
	dataDir string
	repoEnv []string
	goneEnv []string
}

func (r *recoveryRun) startFaultRun(ctx context.Context) (*faultRun, error) {
	dir := filepath.Join(r.root, "faults")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	raw := make([]byte, 24)
	_, _ = rand.Read(raw)
	password := filepath.Join(r.root, "faults.password")
	if err := os.WriteFile(password, []byte(hex.EncodeToString(raw)), 0o600); err != nil {
		return nil, err
	}
	envFor := func(repo string) []string {
		return append(append([]string(nil), r.bareEnv...), "RESTIC_REPOSITORY="+repo, "RESTIC_PASSWORD_FILE="+password)
	}
	own := *r
	own.resticEnv = envFor(filepath.Join(r.root, "faults-repo"))
	f := &faultRun{recoveryRun: &own, repoEnv: own.resticEnv, goneEnv: envFor(filepath.Join(r.root, "faults-gone"))}
	if err := f.runRestic(ctx, io.Discard, "init", "--quiet"); err != nil {
		return nil, err
	}
	srv, err := own.startLive(ctx, dir)
	if err != nil {
		return nil, err
	}
	f.srv, f.dataDir = srv, srv.DataDir()
	if f.client, err = NewClient(srv.Base, false); err != nil {
		srv.Stop()
		return nil, err
	}
	if _, err := WaitReady(ctx, f.client, r.cfg.ReadyTimeout); err != nil {
		srv.Stop()
		return nil, err
	}
	return f, nil
}

func (r *recoveryRun) injectFaults(ctx context.Context, results *RecoveryResults) error {
	fmt.Fprintln(r.log, "F5: a full disk during a backup, and the repository unreachable for three nights")
	f, err := r.startFaultRun(ctx)
	if err != nil {
		return err
	}
	defer f.srv.Stop()
	faults := &FaultResults{}
	results.Faults = faults
	if faults.DiskFull, err = f.diskFull(ctx); err != nil {
		return err
	}
	if faults.Unreachable, err = f.unreachable(ctx); err != nil {
		return err
	}
	results.Failures = append(results.Failures, faultVerdicts(faults)...)
	return nil
}

func (f *faultRun) health(ctx context.Context) (string, int) {
	req, err := f.client.request(ctx, http.MethodGet, "/healthz/backup", nil)
	if err != nil {
		return "unreadable", 0
	}
	resp, err := f.client.http.Do(req)
	if err != nil {
		return "unreadable", 0
	}
	defer resp.Body.Close()
	var reply struct {
		Status string `json:"status"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&reply) != nil {
		return "unreadable", resp.StatusCode
	}
	return closedHealth(reply.Status), resp.StatusCode
}

func limitedCommand(blocks int64, name string, args ...string) (string, []string) {
	script := `ulimit -f "$1" || exit ` + strconv.Itoa(limitUnavailable) + `; shift; exec "$@"`
	return "sh", append([]string{"-c", script, "sh", strconv.FormatInt(blocks, 10), name}, args...)
}

func limitRefused(err error) bool {
	var exit *exec.ExitError
	return errors.As(err, &exit) && exit.ExitCode() == limitUnavailable
}

func (f *faultRun) attempt(ctx context.Context, env []string, blocks int64) error {
	name, args := f.cfg.Bin, scheduleArgs(faultRetries, faultCheckWait, f.restic, f.dataDir)
	if blocks > 0 {
		name, args = limitedCommand(blocks, name, args...)
	}
	return f.command(ctx, env, io.Discard, name, args...)
}

func (f *faultRun) diskFull(ctx context.Context) (*DiskFull, error) {
	d := &DiskFull{}
	if runtime.GOOS == "windows" {
		d.Result = resultUnsupported
		return d, nil
	}
	if saved := f.attempt(ctx, f.repoEnv, 0) == nil; !saved {
		d.Result = resultBaseline
		return d, nil
	}
	before, err := readBackupStatus(f.dataDir)
	if readable := err == nil; !readable {
		d.Result = resultStatus
		return d, nil
	}
	snapshots, err := f.snapshotCount(ctx)
	if err != nil {
		return d, err
	}
	failed := f.attempt(ctx, f.repoEnv, faultLimitBlocks)
	if limitRefused(failed) {
		d.Result = resultUnsupported
		return d, nil
	}
	d.AttemptFailed = failed != nil
	after, statusErr := readBackupStatus(f.dataDir)
	d.LastSuccessKept = statusErr == nil && after.LastSuccess.Equal(before.LastSuccess) && after.LastSnapshot == before.LastSnapshot
	d.ErrorRecorded = statusErr == nil && after.LastError != "" && after.Failures > 0
	now, countErr := f.snapshotCount(ctx)
	d.SnapshotsUnchanged = countErr == nil && now == snapshots
	d.HealthAfter, _ = f.health(ctx)
	if err := f.partialArchives(ctx, d); err != nil {
		return d, err
	}
	if d.Result == "" {
		d.Result = diskFullResult(*d)
	}
	return d, nil
}

func (f *faultRun) partialArchives(ctx context.Context, d *DiskFull) error {
	backupTo := func(stdout io.Writer, out string) error {
		name, args := limitedCommand(faultLimitBlocks, f.cfg.Bin, "backup", "-uncompressed", "-data-dir", f.dataDir, out)
		return f.command(ctx, f.bareEnv, stdout, name, args...)
	}
	dir := filepath.Join(f.root, "faults-partial")
	defer os.RemoveAll(dir)
	target := filepath.Join(dir, "target")
	if err := os.MkdirAll(target, 0o700); err != nil {
		return err
	}
	partial := filepath.Join(dir, partialArchiveName)
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	out, err := root.OpenFile(partialArchiveName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	streamed := backupTo(out, "-")
	if err := out.Close(); err != nil {
		return err
	}
	filed := backupTo(io.Discard, filepath.Join(target, "backup.tar"))
	if streamed == nil || filed == nil {
		d.Result = resultLimitMissed
		return nil
	}
	rep, _, err := f.restore(ctx, filepath.Join(dir, "restored"), partial)
	d.PartialRefused = refusedRestore(rep, err)
	_, statErr := os.Stat(filepath.Join(dir, "restored", "data", databaseFile))
	d.PartialLeftNoDatabase = errors.Is(statErr, os.ErrNotExist)
	left, readErr := os.ReadDir(target)
	d.FileTargetLeftNothing = readErr == nil && len(left) == 0
	return nil
}

func (f *faultRun) readStatus(u *UnreachableRepository) (backupStatus, bool) {
	st, err := readBackupStatus(f.dataDir)
	if err != nil {
		u.Result = resultStatus
		return st, false
	}
	return st, true
}

func (f *faultRun) unreachable(ctx context.Context) (*UnreachableRepository, error) {
	u := &UnreachableRepository{Nights: faultNights, LastSuccessKept: true, ErrorRecorded: true}
	if err := os.RemoveAll(filepath.Join(f.dataDir, statusDirectory)); err != nil {
		return u, err
	}
	if saved := f.attempt(ctx, f.repoEnv, 0) == nil; !saved {
		u.Result = resultBaseline
		return u, nil
	}
	base, ok := f.readStatus(u)
	if !ok {
		return u, nil
	}
	if due, known := documentedDueBy(base); known {
		u.DueByAsDocumented = base.DueBy.Equal(due)
	}
	success := base.LastSuccess
	for night := 1; night <= faultNights; night++ {
		if night > 1 {
			if err := shiftStatus(f.dataDir, nightLength); err != nil {
				return u, err
			}
			success = success.Add(-nightLength)
		}
		failed := f.attempt(ctx, f.goneEnv, 0)
		st, ok := f.readStatus(u)
		if !ok {
			return u, nil
		}
		if failed != nil {
			u.FailedNights++
		}
		u.LastSuccessKept = u.LastSuccessKept && st.LastSuccess.Equal(success)
		u.ErrorRecorded = u.ErrorRecorded && st.LastError != "" && st.Failures == 1
		if night == 1 {
			u.HealthAfterFailure, _ = f.health(ctx)
			if err := f.crossDueBy(ctx, u, st, &success); err != nil {
				return u, err
			}
		}
	}
	u.HealthAfterNights, u.HTTPAfterNights = f.health(ctx)
	u.Result = unreachableResult(*u)
	return u, nil
}

func (f *faultRun) crossDueBy(ctx context.Context, u *UnreachableRepository, st backupStatus, success *time.Time) error {
	before := max(time.Until(st.DueBy)-boundaryMargin, 0)
	if err := shiftStatus(f.dataDir, before); err != nil {
		return err
	}
	u.HealthBeforeDueBy, _ = f.health(ctx)
	if err := shiftStatus(f.dataDir, 2*boundaryMargin); err != nil {
		return err
	}
	*success = success.Add(-before - 2*boundaryMargin)
	u.HealthAfterDueBy, u.HTTPAfterDueBy = f.health(ctx)
	return nil
}
