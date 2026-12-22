package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/backup"
	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/removals"
	"taskto.ai/taskto/internal/restoreverify"
	"taskto.ai/taskto/internal/retention"
	"taskto.ai/taskto/internal/serverkey"
	"taskto.ai/taskto/internal/serversettings"
)

func removalsLogOutside(cfg config.Config) error {
	if cfg.RemovalsLogDir == "" {
		return nil
	}
	data, err := resolveExisting(cfg.DataDir)
	if err != nil {
		return err
	}
	logDir, err := resolveExisting(cfg.RemovalsLogDir)
	if err != nil {
		return err
	}
	for _, pair := range [][2]string{{data, logDir}, {logDir, data}} {
		if rel, err := filepath.Rel(pair[0], pair[1]); err == nil && filepath.IsLocal(rel) {
			return errors.New("removals_log_dir must be outside the data directory, and not hold it: a restore replaces the data directory and must find the log as it was")
		}
	}
	return nil
}

func replayAccounts(sqlDB *sql.DB, cfg config.Config, grace retention.GraceReader) (*auth.Service, func()) {
	accounts := auth.New(sqlDB, auth.Options{AccountDeletionGrace: time.Duration(cfg.AccountDeletionDays) * 24 * time.Hour})
	if grace != nil {
		accounts.SetAccountDeletionGraceReader(grace)
	}
	return accounts, func() { _ = accounts.Shutdown(context.Background()) }
}

func replayAppliers(sqlDB *sql.DB, cfg config.Config, grace retention.GraceReader) (removals.Appliers, func()) {
	accounts, stop := replayAccounts(sqlDB, cfg, grace)
	return removals.Appliers{Accounts: accounts, Spaces: access.New(sqlDB, nil)}, stop
}

func restoreAppliers(sqlDB *sql.DB, cfg config.Config, grace retention.GraceReader) (removals.Appliers, func()) {
	accounts, stop := replayAccounts(sqlDB, cfg, grace)
	return removals.Appliers{Accounts: accounts, Spaces: access.New(sqlDB, nil), Delay: accounts}, stop
}

func startRemovals(ctx context.Context, cfg config.Config, sqlDB *sql.DB, recorder *removals.Recorder, grace retention.GraceReader) error {
	appliers, stop := replayAppliers(sqlDB, cfg, grace)
	defer stop()
	res, err := recorder.Start(ctx, sqlDB, cfg.RemovalsLogDir, appliers)
	if err != nil {
		if _, ok := removals.ProblemOf(err); ok {
			return fmt.Errorf("the removals log (%s): %w (docs/install.md#the-removals-log)", cfg.RemovalsLogDir, err)
		}
		return fmt.Errorf("the removals log (%s): %w", cfg.RemovalsLogDir, err)
	}
	if cfg.RemovalsLogDir == "" {
		slog.Info("removals log: off; a restore needs -without-removals-log (docs/install.md#the-removals-log)")
		return nil
	}
	if res.After > 0 {
		slog.Warn("removals log: re-applied removals this database didn't have", "records", res.After,
			"applied", res.Applied, "unchanged", res.Unchanged, "skipped", res.Skipped, "reversed", res.Reversed)
	}
	if res.LeftWithoutAdmin > 0 {
		slog.Error("removals log: the replay left workspaces with no admin; give one back with taskto grant-admin (docs/install.md#the-removals-log)",
			"code", removals.WarningNoAdmin, "workspaces", res.LeftWithoutAdmin, "ids", idList(res.NoAdmin))
	}
	return nil
}

type restoreRemovals struct {
	cfg      config.Config
	contents removals.Contents
	readErr  error
	accept   bool
	res      removals.Result
	without  removals.Problem
	short    bool
	ran      bool
	known    time.Time
}

func newRestoreRemovals(cfg config.Config, accept bool) (*restoreRemovals, error) {
	r := &restoreRemovals{cfg: cfg, accept: accept}
	r.contents, r.readErr = removals.Read(cfg.RemovalsLogDir)
	if r.readErr == nil {
		return r, nil
	}
	p, _ := removals.ProblemOf(r.readErr)
	if !accept {
		return nil, fmt.Errorf("%s: %w; nothing was restored. Restore with the removals log the server writes (removals_log_dir), on a new machine put the one your newest backup carries there first (taskto restore-removals-log), or pass -without-removals-log to accept that members removed, disabled or deleted after the backup come back (docs/install.md#the-removals-log)", p, r.readErr)
	}
	r.without = p
	return r, nil
}

func (r *restoreRemovals) apply(ctx context.Context, e backup.Extracted) error {
	if !slices.Contains(e.Databases, db.FileName) {
		return nil
	}
	r.ran = true
	sqlDB, err := db.Open(ctx, filepath.Join(e.DataDir, db.FileName))
	if err != nil {
		return err
	}
	defer sqlDB.Close()
	if _, err := db.Migrate(ctx, sqlDB); err != nil {
		return fmt.Errorf("bring the restored database up to date to replay the removals log: %w", err)
	}
	appliers, stop := restoreAppliers(sqlDB, r.cfg, restoredGrace(sqlDB, r.cfg, e.DataDir))
	defer stop()
	if r.without != "" {
		r.res.Delayed, err = removals.RecordWithoutLog(ctx, sqlDB, r.without, appliers.Delay)
		return err
	}
	r.res, err = removals.Replay(ctx, sqlDB, r.contents, appliers, r.accept)
	p, isProblem := removals.ProblemOf(err)
	if err == nil {
		r.known, _ = removals.KnownUntil(r.cfg.RemovalsLogDir, r.contents, e.Manifest.Created, e.Removals.Adoption)
		if r.res.Behind {
			r.known = e.Manifest.Created
		}
	}
	switch {
	case err == nil && r.res.Short:
		r.short = true
		_, err = removals.RecordWithoutLog(ctx, sqlDB, removals.ProblemTooShort, nil)
		return err
	case err == nil:
		return nil
	case isProblem && r.accept:
		r.without, r.res = p, removals.Result{}
		r.res.Delayed, err = removals.RecordWithoutLog(ctx, sqlDB, p, appliers.Delay)
		return err
	case p == removals.ProblemOtherInstallation:
		return fmt.Errorf("%w; nothing was restored. On a new machine this is the log its empty server began: put the one your newest backup carries in its place first (taskto restore-removals-log -set-aside), then restore again. Only when no backup carries one, pass -without-removals-log to accept that members removed, disabled or deleted after the backup come back (docs/install.md#restore-on-a-new-machine)", err)
	case isProblem:
		return fmt.Errorf("%s: %w; nothing was restored. Pass -without-removals-log to restore anyway (docs/install.md#the-removals-log)", p, err)
	}
	return fmt.Errorf("replay the removals log: %w", err)
}

func restoredGrace(sqlDB *sql.DB, cfg config.Config, dataDir string) retention.GraceReader {
	key, err := serverkey.LoadExisting(dataDir)
	if err != nil {
		return nil
	}
	settings, err := serversettings.New(sqlDB, key, cfg, serversettings.Options{})
	if err != nil {
		return nil
	}
	return settings.GraceReader()
}

func (r *restoreRemovals) report(stderr io.Writer) {
	if !r.ran {
		return
	}
	defer r.reportDelayed(stderr)
	if r.without != "" {
		fmt.Fprintf(stderr, "taskto restore: removals log: %s: restored without replaying it, as -without-removals-log asks; recorded in each workspace's audit log\n", r.without)
		return
	}
	fmt.Fprintf(stderr, "taskto restore: removals log: %d records after the backup: %d re-applied, %d already so, %d skipped (not in the backup), %d undone later (a disable or deletion reversed after it)\n",
		r.res.After, r.res.Applied, r.res.Unchanged, r.res.Skipped, r.res.Reversed)
	if !r.known.IsZero() {
		fmt.Fprintf(stderr, "taskto restore: warning: removals are known only up to %s: the removals log here is a backup's copy, or ends before this backup. A member removed, an account disabled or a deletion asked for after that is back: remove them again (docs/install.md#restore-on-a-new-machine)\n", stamp(r.known))
	}
	if n := r.res.LeftWithoutAdmin; n > 0 {
		fmt.Fprintf(stderr, "taskto restore: warning %s: %d workspaces have no admin left after the replay (ids %s); give one back with taskto grant-admin -workspace ID EMAIL (docs/install.md#the-removals-log)\n",
			removals.WarningNoAdmin, n, idList(r.res.NoAdmin))
	}
	if r.short {
		fmt.Fprintf(stderr, "taskto restore: removals log: %s: it no longer holds every removal made after this backup; what it held was re-applied, as -without-removals-log allows; recorded in each workspace's audit log\n", removals.ProblemTooShort)
	}
}

func (r *restoreRemovals) reportDelayed(stderr io.Writer) {
	if r.res.Delayed > 0 {
		fmt.Fprintf(stderr, "taskto restore: %d pending account deletions were due before the restore time plus the grace period and now wait until then, so a deletion cancelled after the backup can be cancelled again (docs/install.md#the-removals-log)\n", r.res.Delayed)
	}
}

func (r *restoreRemovals) step() (restoreverify.Result, map[string]int64) {
	if !r.ran {
		return restoreverify.Skipped, nil
	}
	if r.without != "" {
		return restoreverify.Skipped, map[string]int64{"log": 0, "deletions_delayed": int64(r.res.Delayed)}
	}
	result := restoreverify.Pass
	if r.short {
		result = restoreverify.Skipped
	}
	return result, map[string]int64{"log": 1, "records": int64(r.res.Records), "after_backup": int64(r.res.After),
		"applied": int64(r.res.Applied), "unchanged": int64(r.res.Unchanged), "skipped": int64(r.res.Skipped),
		"reversed": int64(r.res.Reversed), "left_without_admin": int64(r.res.LeftWithoutAdmin), "deletions_delayed": int64(r.res.Delayed)}
}

func idList(ids []int64) string {
	parts := make([]string, len(ids))
	for i, id := range ids {
		parts[i] = strconv.FormatInt(id, 10)
	}
	return strings.Join(parts, ", ")
}
