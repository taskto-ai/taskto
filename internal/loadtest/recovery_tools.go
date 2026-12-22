package loadtest

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type backupStatus struct {
	LastSuccess  time.Time `json:"last_success"`
	LastSnapshot string    `json:"last_snapshot"`
	LastDuration *float64  `json:"last_duration_seconds"`
	LastBytes    *int64    `json:"last_bytes"`
	LastAdded    *int64    `json:"last_added_bytes"`
	LastError    string    `json:"last_error"`
	Failures     int       `json:"failures"`
	DueBy        time.Time `json:"due_by"`

	At                string `json:"at"`
	Retries           int    `json:"retries"`
	RetryEverySeconds int64  `json:"retry_every_seconds"`
}

func readBackupStatus(dataDir string) (backupStatus, error) {
	var st backupStatus
	raw, err := os.ReadFile(filepath.Join(dataDir, "backup-schedule", "status.json"))
	if err != nil {
		return st, err
	}
	return st, json.Unmarshal(raw, &st)
}

func (r *recoveryRun) command(ctx context.Context, env []string, stdout io.Writer, name string, args ...string) error {
	return r.commandStderr(ctx, env, stdout, r.log, name, args...)
}

func (r *recoveryRun) commandStderr(ctx context.Context, env []string, stdout, stderr io.Writer, name string, args ...string) error {
	c := exec.CommandContext(ctx, name, args...)
	c.Env = env
	c.Stdout = stdout
	c.Stderr = stderr
	return c.Run()
}

func (r *recoveryRun) runRestic(ctx context.Context, stdout io.Writer, args ...string) error {
	return r.command(ctx, r.resticEnv, stdout, r.restic, args...)
}

func (r *recoveryRun) snapshotCount(ctx context.Context) (int, error) {
	var out bytes.Buffer
	if err := r.runRestic(ctx, &out, "snapshots", "--json"); err != nil {
		return 0, err
	}
	var snapshots []json.RawMessage
	if err := json.Unmarshal(out.Bytes(), &snapshots); err != nil {
		return 0, err
	}
	return len(snapshots), nil
}

func (r *recoveryRun) prepareRepo(ctx context.Context, results *RecoveryResults) error {
	repo, passwordFile := r.cfg.Repo, r.cfg.RepoPasswordFile
	results.Repository = "named"
	if repo == "" {
		results.Repository = "temporary"
		repo = filepath.Join(r.root, "repo")
		passwordFile = filepath.Join(r.root, "repo.password")
		raw := make([]byte, 24)
		_, _ = rand.Read(raw)
		if err := os.WriteFile(passwordFile, []byte(hex.EncodeToString(raw)), 0o600); err != nil {
			return err
		}
	}
	r.resticEnv = append(append([]string(nil), r.bareEnv...), "RESTIC_REPOSITORY="+repo, "RESTIC_PASSWORD_FILE="+passwordFile)
	var version bytes.Buffer
	if err := r.runRestic(ctx, &version, "version"); err != nil {
		return err
	}
	results.ResticVersion = CleanText(strings.SplitN(version.String(), "\n", 2)[0])
	if results.Repository == "temporary" {
		return r.runRestic(ctx, io.Discard, "init", "--quiet")
	}
	n, err := r.snapshotCount(ctx)
	if err != nil {
		return fmt.Errorf("the repository named by -repo can't be read: %w", err)
	}
	if n > 0 {
		return errors.New("the repository named by -repo already holds snapshots: name a new one made for this run, never the one a server backs up to")
	}
	return nil
}

const databaseFile = "taskto.db"

const changedWhileBackedUp = "changed while it was backed up"

var errBackupChanged = errors.New("a file changed while it was backed up")

func scheduleArgs(retries int, wait time.Duration, resticProgram, dataDir string) []string {
	return []string{"backup-schedule", "-now", "-retries", strconv.Itoa(retries), "-retry-every", time.Hour.String(),
		"-check-timeout", wait.String(), "-restic", resticProgram, "-data-dir", dataDir}
}

func (r *recoveryRun) backupNow(ctx context.Context, env []string, resticProgram, dataDir string, wait time.Duration) error {
	var stderr bytes.Buffer
	err := r.commandStderr(ctx, env, io.Discard, io.MultiWriter(r.log, &stderr), r.cfg.Bin, scheduleArgs(0, wait, resticProgram, dataDir)...)
	if err != nil && strings.Contains(stderr.String(), changedWhileBackedUp) {
		return fmt.Errorf("%w: %w", errBackupChanged, err)
	}
	return err
}

func (r *recoveryRun) backup(ctx context.Context, dataDir string) (backupStatus, error) {
	if err := r.backupNow(ctx, r.resticEnv, r.restic, dataDir, time.Minute); err != nil {
		return backupStatus{}, fmt.Errorf("the backup: %w", err)
	}
	return readBackupStatus(dataDir)
}

const backupTries = 5

type backupAttempts struct {
	Count  int
	LastMS int64
}

func (r *recoveryRun) backupRetrying(ctx context.Context, dataDir string, onStart func()) (backupStatus, backupAttempts, error) {
	var (
		err   error
		tries backupAttempts
	)
	for tries.Count < backupTries && ctx.Err() == nil {
		if tries.Count > 0 {
			if err := sleepCtx(ctx, r.retryPause); err != nil {
				return backupStatus{}, tries, err
			}
		}
		tries.Count++
		onStart()
		start := time.Now()
		var st backupStatus
		st, err = r.backup(ctx, dataDir)
		tries.LastMS = ms(time.Since(start))
		if err == nil {
			return st, tries, nil
		}
		if !errors.Is(err, errBackupChanged) {
			break
		}
	}
	return backupStatus{}, tries, err
}

func (r *recoveryRun) backupFigures(ctx context.Context, w *World, srv *Server, results *RecoveryResults) (string, error) {
	figures := &BackupFigures{DataBytes: dirBytes(srv.DataDir())}
	results.Backup = figures
	start := time.Now()
	quiet, err := r.backup(ctx, srv.DataDir())
	if err != nil {
		return "", err
	}
	figures.WallMS = ms(time.Since(start))
	figures.ResticSeconds, figures.ArchiveBytes, figures.AddedBytes = quiet.LastDuration, quiet.LastBytes, quiet.LastAdded
	if results.Repository == "temporary" {
		n := dirBytes(filepath.Join(r.root, "repo"))
		figures.RepositoryBytes = &n
	}
	access := w.docAccess()
	figures.Baseline = runDocumentLevel(ctx, w, access, r.cfg.Clients, r.cfg.Duration, mixWriteRatio, r.cfg.Seed)
	mixCtx, stopMix := context.WithCancel(ctx)
	during := make(chan LevelResult, 1)
	go func() {
		during <- runDocumentLevel(mixCtx, w, access, r.cfg.Clients, time.Hour, mixWriteRatio, r.cfg.Seed+1)
	}()
	start = time.Now()
	_, tries, err := r.backupRetrying(ctx, srv.DataDir(), func() {})
	figures.LoadedWallMS, figures.LoadedAttempts, figures.LoadedLastAttemptMS = ms(time.Since(start)), tries.Count, tries.LastMS
	stopMix()
	figures.During = <-during
	switch {
	case errors.Is(err, errBackupChanged):
		results.Findings = append(results.Findings, "f1_backup_changed_under_load")
	case err != nil:
		results.Failures = append(results.Failures, "f1_backup_failed_under_load")
	}
	return quiet.LastSnapshot, nil
}

func (r *recoveryRun) fetch(ctx context.Context, snapshot, archive string) error {
	f, err := os.OpenFile(archive, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	err = r.runRestic(ctx, f, "dump", snapshot, "taskto.tar")
	return errors.Join(err, f.Close())
}

type verifyReport struct {
	OK    bool `json:"ok"`
	Steps []struct {
		Code       string `json:"code"`
		Result     string `json:"result"`
		DurationMS int64  `json:"duration_ms"`
	} `json:"steps"`
}

const removalsLogName = "removals.log"

func removalsLogOf(dir string) string { return filepath.Join(dir, "removals-log") }

func serverOptions(bin, dir string) StartOptions {
	return StartOptions{Bin: bin, Flags: []string{"-removals-log-dir", removalsLogOf(dir)}}
}

func (r *recoveryRun) startLive(ctx context.Context, dir string) (*Server, error) {
	if err := os.MkdirAll(removalsLogOf(dir), 0o700); err != nil {
		return nil, err
	}
	r.liveLog = removalsLogOf(dir)
	return StartServerIn(ctx, serverOptions(r.cfg.Bin, dir), dir)
}

func (r *recoveryRun) takeOverLog(dir string) error {
	if r.liveLog == "" {
		return errors.New("no server of this run has a removals log to restore with")
	}
	if err := os.MkdirAll(removalsLogOf(dir), 0o700); err != nil {
		return err
	}
	in, err := os.Open(filepath.Join(r.liveLog, removalsLogName))
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(filepath.Join(removalsLogOf(dir), removalsLogName), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	return errors.Join(err, out.Sync(), out.Close())
}

func (r *recoveryRun) restore(ctx context.Context, dir, archive string) (verifyReport, time.Duration, error) {
	var rep verifyReport
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return rep, 0, err
	}
	if err := r.takeOverLog(dir); err != nil {
		return rep, 0, fmt.Errorf("the removals log: %w", err)
	}
	start := time.Now()
	err := r.command(ctx, r.bareEnv, io.Discard, r.cfg.Bin, "restore", "-verify", "-require-sealed",
		"-report", filepath.Join(dir, "report.json"), "-removals-log-dir", removalsLogOf(dir),
		"-data-dir", filepath.Join(dir, "data"), archive)
	wall := time.Since(start)
	if raw, readErr := os.ReadFile(filepath.Join(dir, "report.json")); readErr == nil {
		_ = json.Unmarshal(raw, &rep)
	}
	return rep, wall, err
}

func (r *recoveryRun) archivePath(label string) (string, error) {
	dir := filepath.Join(r.root, "archives")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	return filepath.Join(dir, label+".tar"), nil
}

func (r *recoveryRun) recoverFrom(ctx context.Context, label, snapshot string, begin time.Time, keepArchive bool, serve func(context.Context, *Client, int64) error) (Recovery, error) {
	rec := Recovery{Steps: map[string]string{}}
	dir := filepath.Join(r.root, label)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return rec, err
	}
	archive, err := r.archivePath(label)
	if err != nil {
		return rec, err
	}
	step := time.Now()
	if err := r.fetch(ctx, snapshot, archive); err != nil {
		_ = os.Remove(archive)
		return rec, fmt.Errorf("fetch: %w", err)
	}
	rec.FetchMS = ms(time.Since(step))
	rep, wall, err := r.restore(ctx, dir, archive)
	if !keepArchive {
		_ = os.Remove(archive)
	}
	for _, s := range rep.Steps {
		rec.Steps[CleanCode(s.Code)] = CleanCode(s.Result)
		if s.Code == "extract" {
			rec.RestoreMS = s.DurationMS
		}
	}
	rec.VerifyMS = max(ms(wall)-rec.RestoreMS, 0)
	rec.VerifiedMS = rec.FetchMS + ms(wall)
	rec.Verified = err == nil && rep.OK
	if err != nil && len(rep.Steps) == 0 {
		return rec, fmt.Errorf("restore: %w", err)
	}
	step = time.Now()
	srv, err := StartServerIn(ctx, serverOptions(r.cfg.Bin, dir), dir)
	if err != nil {
		return rec, err
	}
	defer srv.Stop()
	client, err := NewClient(srv.Base, false)
	if err != nil {
		return rec, err
	}
	if _, err := WaitReady(ctx, client, r.cfg.ReadyTimeout); err != nil {
		return rec, err
	}
	rec.StartMS = ms(time.Since(step))
	rec.HealthyMS = rec.VerifiedMS + rec.StartMS
	step = time.Now()
	workspace, err := Login(ctx, client, r.email, r.password, 0)
	if err != nil {
		return rec, err
	}
	if serve != nil {
		if err := serve(ctx, client, workspace); err != nil {
			return rec, err
		}
	}
	rec.ServeMS = ms(time.Since(step))
	rec.TotalMS = ms(time.Since(begin))
	return rec, nil
}

func dirBytes(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && d.Type().IsRegular() {
			if info, infoErr := d.Info(); infoErr == nil {
				total += info.Size()
			}
		}
		return nil
	})
	return total
}

func refusedRestore(rep verifyReport, err error) bool {
	var exit *exec.ExitError
	if errors.As(err, &exit) && !rep.OK {
		return true
	}
	for _, s := range rep.Steps {
		if s.Code == "extract" && s.Result == "fail" {
			return true
		}
	}
	return false
}

func (r *recoveryRun) restoreGuards(ctx context.Context, archive string) (RestoreGuards, error) {
	var g RestoreGuards
	dir := filepath.Join(r.root, "guards")
	defer os.RemoveAll(dir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return g, err
	}
	info, err := os.Stat(archive)
	if err != nil {
		return g, err
	}
	truncated := filepath.Join(dir, "truncated.tar")
	if err := copyPrefix(archive, truncated, info.Size()/2); err != nil {
		return g, err
	}
	truncatedDir := filepath.Join(dir, "truncated")
	rep, _, err := r.restore(ctx, truncatedDir, truncated)
	g.TruncatedRefused = refusedRestore(rep, err)
	_, statErr := os.Stat(filepath.Join(truncatedDir, "data", databaseFile))
	g.TruncatedLeftNoDatabase = errors.Is(statErr, fs.ErrNotExist)
	_ = os.Remove(truncated)
	stray := filepath.Join(dir, "occupied", "data", "stray")
	if err := os.MkdirAll(filepath.Dir(stray), 0o700); err != nil {
		return g, err
	}
	if err := os.WriteFile(stray, []byte("kept"), 0o600); err != nil {
		return g, err
	}
	rep, _, err = r.restore(ctx, filepath.Join(dir, "occupied"), archive)
	g.NonEmptyRefused = refusedRestore(rep, err)
	entries, _ := os.ReadDir(filepath.Dir(stray))
	kept, _ := os.ReadFile(stray)
	g.NonEmptyUntouched = len(entries) == 1 && string(kept) == "kept"
	return g, nil
}

func copyPrefix(src, dst string, n int64) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.CopyN(out, in, n)
	return errors.Join(err, out.Close())
}
