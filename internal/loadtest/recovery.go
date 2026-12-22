package loadtest

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	RecoveryFormat   = 1
	mixWriteRatio    = 0.2
	backupRetryPause = 2 * time.Second
)

func stepFailed(result string) bool { return result == "fail" || result == "unreadable" }

func stepVerdicts(prefix string, rec *Recovery) (failures []string) {
	if rec == nil {
		return nil
	}
	for _, code := range slices.Sorted(maps.Keys(rec.Steps)) {
		if stepFailed(rec.Steps[code]) {
			failures = append(failures, prefix+"_step_failed_"+code)
		}
	}
	if !rec.Verified && len(failures) == 0 {
		failures = append(failures, prefix+"_not_verified")
	}
	return failures
}

type RecoveryConfig struct {
	Bin, Restic, Repo, RepoPasswordFile, Out, Commit string
	DataBytes                                        int64
	Seed                                             uint64
	Clients                                          int
	Duration, RPOTail, ReadyTimeout                  time.Duration
}

func (c RecoveryConfig) Validate() error {
	switch {
	case c.Commit != "" && !commitPattern.MatchString(c.Commit):
		return errors.New("-commit: a lowercase hexadecimal commit id of 7 to 64 digits")
	case (c.Repo == "") != (c.RepoPasswordFile == ""):
		return errors.New("-repo and -repo-password-file go together")
	case c.DataBytes < 0:
		return errors.New("-data-gib can't be negative")
	case c.Clients < 1 || c.Clients > 4096:
		return errors.New("-clients: a number of clients from 1 to 4096")
	}
	return nil
}

type BulkCounts struct {
	Spaces     int   `json:"spaces"`
	LargeFiles int   `json:"large_files"`
	Documents  int   `json:"documents"`
	Cards      int   `json:"cards"`
	Bytes      int64 `json:"bytes"`
}

type BackupFigures struct {
	DataBytes           int64       `json:"data_bytes"`
	WallMS              int64       `json:"wall_ms"`
	ResticSeconds       *float64    `json:"restic_seconds"`
	ArchiveBytes        *int64      `json:"archive_bytes"`
	AddedBytes          *int64      `json:"added_bytes"`
	RepositoryBytes     *int64      `json:"repository_bytes"`
	LoadedWallMS        int64       `json:"under_load_wall_ms"`
	LoadedAttempts      int         `json:"under_load_attempts"`
	LoadedLastAttemptMS int64       `json:"under_load_last_attempt_ms"`
	Baseline            LevelResult `json:"baseline"`
	During              LevelResult `json:"during"`
}

type RestoreGuards struct {
	TruncatedRefused        bool `json:"truncated_archive_refused"`
	TruncatedLeftNoDatabase bool `json:"truncated_archive_left_no_database"`
	NonEmptyRefused         bool `json:"non_empty_directory_refused"`
	NonEmptyUntouched       bool `json:"non_empty_directory_untouched"`
}

type Recovery struct {
	FetchMS    int64             `json:"fetch_ms"`
	RestoreMS  int64             `json:"restore_ms"`
	VerifyMS   int64             `json:"verify_ms"`
	StartMS    int64             `json:"start_ms"`
	ServeMS    int64             `json:"serve_ms"`
	VerifiedMS int64             `json:"verified_ms"`
	HealthyMS  int64             `json:"healthy_ms"`
	TotalMS    int64             `json:"total_ms"`
	Verified   bool              `json:"verified"`
	Steps      map[string]string `json:"verify_steps"`
}

type RPOResult struct {
	BackupAttempts      int    `json:"backup_attempts"`
	AckedBeforeBackup   int    `json:"acked_before_backup"`
	AckedAtKill         int    `json:"acked_at_kill"`
	Restored            int    `json:"restored"`
	GitRestored         int    `json:"git_restored"`
	LostWrites          int    `json:"lost_writes"`
	LossMS              int64  `json:"loss_ms"`
	BackupStartToKillMS int64  `json:"backup_start_to_kill_ms"`
	BackupEndToKillMS   int64  `json:"backup_end_to_kill_ms"`
	WithinBound         bool   `json:"within_bound"`
	WriterExit          string `json:"writer_exit"`
}

type RemovalReplay struct {
	StayedRemoved bool `json:"stayed_removed"`
}

func removalVerdicts(rem *RemovalReplay) []string {
	if rem == nil || rem.StayedRemoved {
		return nil
	}
	return []string{"f4_removal_came_back"}
}

type RecoveryResults struct {
	Format        int            `json:"format"`
	Kind          string         `json:"kind"`
	Seed          uint64         `json:"seed"`
	StartedAt     string         `json:"started_at"`
	Skipped       string         `json:"skipped,omitempty"`
	Hardware      *Hardware      `json:"hardware,omitempty"`
	ResticVersion string         `json:"restic_version,omitempty"`
	Repository    string         `json:"repository,omitempty"`
	Data          *BulkCounts    `json:"data,omitempty"`
	Backup        *BackupFigures `json:"f1_backup,omitempty"`
	Restore       *Recovery      `json:"f2_restore,omitempty"`
	Guards        *RestoreGuards `json:"f2_guards,omitempty"`
	RPO           *RPOResult     `json:"f3_rpo,omitempty"`
	RTO           *Recovery      `json:"f4_rto,omitempty"`
	Removal       *RemovalReplay `json:"f4_removal,omitempty"`
	Faults        *FaultResults  `json:"f5_faults,omitempty"`
	Failures      []string       `json:"failures"`
	Findings      []string       `json:"findings"`
}

type recoveryRun struct {
	cfg        RecoveryConfig
	log        io.Writer
	root       string
	restic     string
	resticEnv  []string
	retryPause time.Duration
	bareEnv    []string
	email      string
	password   string
	liveLog    string
}

func bareEnvironment(home string) []string {
	return []string{"PATH=" + os.Getenv("PATH"), "HOME=" + home}
}

func RunRecovery(ctx context.Context, cfg RecoveryConfig, log io.Writer) (*RecoveryResults, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	results := &RecoveryResults{Format: RecoveryFormat, Kind: "recovery", Seed: cfg.Seed, StartedAt: time.Now().UTC().Format(time.RFC3339), Failures: []string{}, Findings: []string{}}
	resticPath, err := exec.LookPath(cmp.Or(cfg.Restic, "restic"))
	if err != nil {
		results.Skipped = "restic_missing"
		fmt.Fprintln(log, "restic is not installed or not on PATH: the backup and restore scenarios are skipped")
		return results, WriteJSON(cfg.Out, results)
	}
	root, err := os.MkdirTemp("", "taskto-recovery-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(root)
	run := &recoveryRun{cfg: cfg, log: log, root: root, restic: resticPath, bareEnv: bareEnvironment(root), retryPause: backupRetryPause}
	execErr := run.execute(ctx, results)
	if len(results.Failures) > 0 {
		execErr = errors.Join(execErr, fmt.Errorf("recovery checks failed: %s", strings.Join(results.Failures, ", ")))
	}
	return results, errors.Join(execErr, WriteJSON(cfg.Out, results))
}

func (r *recoveryRun) execute(ctx context.Context, results *RecoveryResults) error {
	if err := r.prepareRepo(ctx, results); err != nil {
		return err
	}
	dir := filepath.Join(r.root, "a")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	srv, err := r.startLive(ctx, dir)
	if err != nil {
		return err
	}
	defer srv.Stop()
	admin, err := NewClient(srv.Base, false)
	if err != nil {
		return err
	}
	if _, err := WaitReady(ctx, admin, r.cfg.ReadyTimeout); err != nil {
		return err
	}
	if r.email, r.password, err = SetupOwner(ctx, admin, srv.SetupToken); err != nil {
		return err
	}
	workspace, err := Login(ctx, admin, r.email, r.password, 0)
	if err != nil {
		return err
	}
	hardware := ReadHardware(srv.DataDir(), srv.Version, r.cfg.Commit, nil)
	hardware.HardwareOf = hardwareOfServer
	results.Hardware = &hardware
	profile, _ := LookupProfile("smoke")
	world, err := Populate(ctx, admin, workspace, Generate(profile, r.cfg.Seed), r.cfg.Seed)
	if err != nil {
		return err
	}
	fmt.Fprintf(r.log, "filling about %d MiB of git, large files and database rows\n", r.cfg.DataBytes>>20)
	bulk, err := world.FillBulk(ctx, r.cfg.DataBytes, r.cfg.Seed)
	results.Data = &bulk
	if err != nil {
		return err
	}
	fmt.Fprintln(r.log, "F1: backing up, quiet and then under the documents mix")
	snapshot, err := r.backupFigures(ctx, world, srv, results)
	if err != nil {
		return err
	}
	fmt.Fprintln(r.log, "F2: restoring into an empty directory")
	rec, err := r.recoverFrom(ctx, "f2", snapshot, time.Now(), true, nil)
	results.Restore = &rec
	if err != nil {
		return err
	}
	if !rec.Verified {
		results.Failures = append(results.Failures, "f2_not_verified")
	}
	archive, err := r.archivePath("f2")
	if err != nil {
		return err
	}
	guards, err := r.restoreGuards(ctx, archive)
	_ = os.Remove(archive)
	results.Guards = &guards
	if err != nil {
		return err
	}
	if !guards.TruncatedRefused || !guards.TruncatedLeftNoDatabase || !guards.NonEmptyRefused || !guards.NonEmptyUntouched {
		results.Failures = append(results.Failures, "f2_restore_guard")
	}
	fmt.Fprintln(r.log, "F3 and F4: a counter, a backup, kill -9, restore")
	removal := &RemovalReplay{}
	rpo, rto, err := r.rpoAndRTO(ctx, world, srv, removal)
	results.RPO, results.RTO = rpo, rto
	results.Failures = append(results.Failures, stepVerdicts("f4", rto)...)
	if err != nil {
		return err
	}
	results.Removal = removal
	results.Failures = append(results.Failures, removalVerdicts(removal)...)
	failures, findings := rpoVerdicts(rpo)
	results.Failures, results.Findings = append(results.Failures, failures...), append(results.Findings, findings...)
	return r.injectFaults(ctx, results)
}

func ms(d time.Duration) int64 { return d.Milliseconds() }
