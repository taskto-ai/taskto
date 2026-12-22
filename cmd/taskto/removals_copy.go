package main

import (
	"context"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"taskto.ai/taskto/internal/backup"
	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/lockfile"
	"taskto.ai/taskto/internal/removals"
)

const restoreRemovalsLogUsage = "usage: taskto restore-removals-log [-config file] [-data-dir dir] [-removals-log-dir dir] [-set-aside] FILE|-"

func removalsSource(cfg config.Config) backup.RemovalsSource {
	return func(ctx context.Context, database string) (backup.RemovalsCopy, error) {
		var out backup.RemovalsCopy
		raw, c, err := removals.Copy(ctx, cfg.RemovalsLogDir)
		if err == nil {
			out.Adoption = removals.Adoption(cfg.RemovalsLogDir, c.Installation)
			err = checkRemovalsCopy(ctx, database, c)
		}
		if ctx.Err() != nil {
			return backup.RemovalsCopy{}, ctx.Err()
		}
		if err == nil {
			out.Log = raw
			return out, nil
		}
		p, ok := removals.ProblemOf(err)
		if !ok {
			p = removals.ProblemInvalid
		}
		out.Problem = string(p)
		if p == removals.ProblemBehind || p == removals.ProblemTooShort {
			out.Log = raw
		}
		return out, nil
	}
}

func checkRemovalsCopy(ctx context.Context, database string, c removals.Contents) error {
	abs, err := filepath.Abs(database)
	if err != nil {
		return err
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(abs), RawQuery: "mode=ro"}
	sqlDB, err := sql.Open("sqlite", u.String())
	if err != nil {
		return err
	}
	defer sqlDB.Close()
	return removals.CheckCopy(ctx, sqlDB, c)
}

func reportRemovalsCopy(res backup.Result, stderr io.Writer) {
	switch p := removals.Problem(res.RemovalsProblem); {
	case p == "":
	case p == removals.ProblemNotConfigured:
		fmt.Fprintf(stderr, "taskto backup: warning: %s: this backup carries no removals log, since this command isn't told where it is (removals_log_dir): a restore on a new machine can't tell who was removed (docs/install.md#the-removals-log)\n", p)
	case res.RemovalsCarried:
		fmt.Fprintf(stderr, "taskto backup: warning: %s: the removals log doesn't match the database, so the copy in this backup may miss removals (docs/install.md#the-removals-log)\n", p)
	default:
		fmt.Fprintf(stderr, "taskto backup: warning: %s: the data was backed up without the removals log: a restore on a new machine can't tell who was removed (docs/install.md#the-removals-log)\n", p)
	}
}

func runRestoreRemovalsLog(ctx context.Context, args []string, getenv func(string) string, stdin io.Reader, stderr io.Writer) error {
	var logDir string
	var setAside bool
	cfg, in, err := commandConfig("restore-removals-log", restoreRemovalsLogUsage, args, getenv, stderr, func(fs *flag.FlagSet) {
		fs.StringVar(&logDir, "removals-log-dir", "", "the removals log's directory (env TASKTO_REMOVALS_LOG_DIR; default from the config)")
		fs.BoolVar(&setAside, "set-aside", false, "when the log there is damaged or another installation's, such as the empty server's of a new machine, keep it beside under another name and put the backup's in its place")
	})
	if err != nil {
		return err
	}
	if logDir != "" {
		cfg.RemovalsLogDir = logDir
	}
	if !filepath.IsAbs(cfg.RemovalsLogDir) {
		return errors.New("no removals log directory: set removals_log_dir (TASKTO_REMOVALS_LOG_DIR), or pass -removals-log-dir with an absolute path")
	}
	if err := removalsLogOutside(cfg); err != nil {
		return err
	}
	switch _, err := os.Stat(cfg.DataDir); {
	case err == nil:
		lock, err := lockfile.DataDir(cfg.DataDir)
		if err != nil {
			return err
		}
		defer lock.Close()
	case !errors.Is(err, fs.ErrNotExist):
		return err
	}
	r, err := openBackup(in, stdin)
	if err != nil {
		return err
	}
	defer r.Close()
	if in == "-" {
		defer readToTheEnd(ctx, stdin)
	}
	m, c, err := backup.ReadRemovals(ctx, r)
	if errors.Is(err, backup.ErrNoRemovalsLog) {
		return fmt.Errorf("%w: it was made at %s by version %s, before backups carried one or when the log couldn't be read; use the newest backup that carries one", err, stamp(m.Created), m.Version)
	}
	if err != nil {
		return err
	}
	placed, err := removals.Place(cfg.RemovalsLogDir, c.Log, removals.Source{Made: m.Created, Incomplete: c.Problem != ""}, setAside)
	p, _ := removals.ProblemOf(err)
	if p == removals.ProblemDiverged {
		return fmt.Errorf("%w; nothing was changed, and -set-aside doesn't change that. Don't delete either. To restore the lost server's data: note who was removed, disabled or asked to be deleted on this server since its log began (its audit log), move %s to a safe place, run this command again, restore a backup the lost server made, and remove those people again by hand. To keep this server's data instead, leave its log, and remove by hand everyone removed on the lost server after the backup this one was restored from (docs/install.md#when-the-two-logs-differ)", err, filepath.Join(cfg.RemovalsLogDir, removals.FileName))
	}
	if !setAside && (p == removals.ProblemOtherInstallation || p == removals.ProblemInvalid) {
		return fmt.Errorf("%w; nothing was changed. If this is a new machine whose server never held your data, pass -set-aside (docs/install.md#restore-on-a-new-machine)", err)
	}
	if err != nil {
		return err
	}
	if c.Problem != "" {
		reportIncompleteCopy(removals.Problem(c.Problem), placed.Known, stderr)
	}
	if placed.Kept {
		fmt.Fprintln(stderr, "taskto restore-removals-log: the removals log already there is this installation's and holds everything the backup's does: it is kept, and nothing was changed")
		return nil
	}
	if placed.Aside != "" {
		fmt.Fprintf(stderr, "taskto restore-removals-log: the log that was there is kept as %s\n", placed.Aside)
	}
	fmt.Fprintf(stderr, "taskto restore-removals-log: put the removals log of the backup of %s in place: %d records. A removal made after that backup isn't in it: use the newest backup that carries a log, whichever one you restore\n",
		stamp(m.Created), placed.Records)
	return nil
}

func readToTheEnd(ctx context.Context, r io.Reader) {
	buf := make([]byte, 1<<20)
	for ctx.Err() == nil {
		if _, err := r.Read(buf); err != nil {
			return
		}
	}
}

func reportIncompleteCopy(p removals.Problem, known time.Time, stderr io.Writer) {
	since := "it has no record, so it can't say since when"
	if !known.IsZero() {
		since = "its last record is of " + stamp(known)
	}
	fmt.Fprintf(stderr, "taskto restore-removals-log: warning: %s: this backup's removals log didn't match its database when it was made, so removals may be missing from it: %s. Check the members, the disabled accounts and the pending deletions by hand (docs/install.md#restore-on-a-new-machine)\n", p, since)
}

func stamp(t time.Time) string { return t.UTC().Format("2006-01-02 15:04:05 UTC") }
