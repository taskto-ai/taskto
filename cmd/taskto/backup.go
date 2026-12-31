package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"taskto.ai/taskto/internal/backup"
	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/removals"
	"taskto.ai/taskto/internal/restoreverify"
)

const (
	backupUsage  = "usage: taskto backup [-config file] [-data-dir dir] [-uncompressed] FILE|-"
	restoreUsage = "usage: taskto restore [-config file] [-data-dir dir] [-removals-log-dir dir] [-without-removals-log] [-verify [-report FILE] [-sample N] [-require-sealed]] FILE|-"
)

func commandConfig(name, usage string, args []string, getenv func(string) string, stderr io.Writer, extra func(*flag.FlagSet)) (config.Config, string, error) {
	fs := flag.NewFlagSet("taskto "+name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, usage)
		fs.PrintDefaults()
	}
	configFile := fs.String("config", "", "config file to read (env TASKTO_CONFIG)")
	dataDir := fs.String("data-dir", "", "the data directory (env TASKTO_DATA_DIR; default from the config)")
	if extra != nil {
		extra(fs)
	}
	if err := fs.Parse(args); err != nil {
		return config.Config{}, "", err
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return config.Config{}, "", errors.New("want one FILE, or - for standard input or output")
	}
	cfg, err := serverConfig(*configFile, *dataDir, getenv, stderr)
	return cfg, fs.Arg(0), err
}

func serverConfig(configFile, dataDir string, getenv func(string) string, stderr io.Writer) (config.Config, error) {
	var cfgArgs []string
	if configFile != "" {
		cfgArgs = append(cfgArgs, "-config", configFile)
	}
	if dataDir != "" {
		cfgArgs = append(cfgArgs, "-data-dir", dataDir)
	}
	return config.Load(cfgArgs, getenv, stderr)
}

func runBackup(ctx context.Context, args []string, getenv func(string) string, stdout io.Writer, stderr io.Writer) error {
	var opts backup.Options
	cfg, out, err := commandConfig("backup", backupUsage, args, getenv, stderr, func(fs *flag.FlagSet) {
		fs.BoolVar(&opts.Uncompressed, "uncompressed", false,
			"write a plain tar, not a gzipped one: for restic, which compresses, encrypts and deduplicates it")
	})
	if err != nil {
		return err
	}

	opts.Removals = removalsSource(cfg)
	var res backup.Result
	if out == "-" {
		if isTerminal(stdout) {
			return errors.New("standard output is a terminal: redirect it to a file (with docker compose exec, add -T)")
		}
		res, err = backup.Create(ctx, cfg.DataDir, version, stdout, opts)
		if err != nil {
			return err
		}
	} else {
		if res, err = backupToFile(ctx, cfg.DataDir, out, opts); err != nil {
			return err
		}
	}
	for _, p := range res.Skipped {
		fmt.Fprintf(stderr, "taskto backup: skipped %s: not a regular file or directory, or a name the archive keeps for itself\n", p)
	}
	for _, p := range res.Vanished {
		fmt.Fprintf(stderr, "taskto backup: skipped %s: it was removed while the backup ran\n", p)
	}
	for _, p := range res.Damaged {
		fmt.Fprintf(stderr, "taskto backup: warning: the repository %s is damaged: it was backed up as it is\n", p)
	}
	reportRemovalsCopy(res, stderr)
	warningsErr := backup.WriteWarnings(cfg.DataDir, backup.Warnings{Created: res.Created, Damaged: res.Damaged, RemovalsLogProblem: res.RemovalsProblem})
	if st := res.Staging; st.Copied > 0 || st.Linked > 0 {
		fmt.Fprintf(stderr, "taskto backup: repositories staged with %d hard links and %d copies (%d bytes)\n", st.Linked, st.Copied, st.CopiedBytes)
	}
	fmt.Fprintf(stderr, "taskto backup: %s: %d databases (%s) and %d other files\n",
		cfg.DataDir, len(res.Databases), strings.Join(res.Databases, ", "), res.Files)
	if warningsErr != nil {
		return fmt.Errorf("the backup was written but its warnings couldn't be recorded in the backup status: %w", warningsErr)
	}
	return nil
}

func backupToFile(ctx context.Context, dataDir, out string, opts backup.Options) (backup.Result, error) {
	absData, err := filepath.Abs(dataDir)
	if err != nil {
		return backup.Result{}, err
	}
	absOut, err := filepath.Abs(out)
	if err != nil {
		return backup.Result{}, err
	}
	if rel, err := filepath.Rel(absData, absOut); err == nil && filepath.IsLocal(rel) {
		return backup.Result{}, fmt.Errorf("%s is inside the data directory: write the backup somewhere else", out)
	}
	outDir, name := filepath.Dir(absOut), filepath.Base(absOut)
	dir, err := os.OpenRoot(outDir)
	if err != nil {
		return backup.Result{}, err
	}
	defer dir.Close()
	if _, err := dir.Lstat(name); err == nil {
		return backup.Result{}, fmt.Errorf("%s already exists", out)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return backup.Result{}, err
	}

	f, err := os.CreateTemp(outDir, ".taskto-backup-*")
	if err != nil {
		return backup.Result{}, err
	}
	tmp := filepath.Base(f.Name())
	defer func() { _ = dir.Remove(tmp) }()
	res, err := backup.Create(ctx, dataDir, version, f, opts)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return res, err
	}
	err = dir.Link(tmp, name)
	switch {
	case err == nil:
		return res, nil
	case errors.Is(err, fs.ErrExist):
		return res, fmt.Errorf("%s already exists", out)
	}
	if err := copyExclusive(dir, tmp, name); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return res, fmt.Errorf("%s already exists", out)
		}
		return res, err
	}
	return res, nil
}

func copyExclusive(dir *os.Root, src, dst string) (err error) {
	in, err := dir.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := dir.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			_ = dir.Remove(dst)
		}
	}()
	if _, err = io.Copy(out, in); err != nil {
		return err
	}
	return out.Sync()
}

type verifyFlags struct {
	verify        bool
	report        string
	sample        int
	requireSealed bool
	logDir        string
	withoutLog    bool
}

func openBackup(in string, stdin io.Reader) (io.ReadCloser, error) {
	if in == "-" {
		return io.NopCloser(stdin), nil
	}
	f, err := os.Open(in)
	if err != nil {
		return nil, err
	}
	return f, nil
}

func runRestore(ctx context.Context, args []string, getenv func(string) string, stdin io.Reader, stderr io.Writer) error {
	var vf verifyFlags
	cfg, in, err := commandConfig("restore", restoreUsage, args, getenv, stderr, func(fs *flag.FlagSet) {
		fs.BoolVar(&vf.verify, "verify", false, "check the restored data (integrity, row counts, a sample of spaces, sealed values) and time each step")
		fs.StringVar(&vf.report, "report", "", "with -verify, write the JSON report to this new file instead of standard error")
		fs.IntVar(&vf.sample, "sample", restoreverify.DefaultSample, "with -verify, how many spaces' repositories to check")
		fs.BoolVar(&vf.requireSealed, "require-sealed", false, "with -verify, exit non-zero when a sealed value does not open with the restored server.key")
		fs.StringVar(&vf.logDir, "removals-log-dir", "", "the removals log's directory (env TASKTO_REMOVALS_LOG_DIR; default from the config)")
		fs.BoolVar(&vf.withoutLog, "without-removals-log", false, "restore even when the removals log can't be read, accepting that members removed, disabled or deleted after the backup come back; recorded in the audit log")
	})
	if err != nil {
		return err
	}
	if vf.logDir != "" {
		if !filepath.IsAbs(vf.logDir) {
			return errors.New("-removals-log-dir wants an absolute path")
		}
		cfg.RemovalsLogDir = vf.logDir
	}
	if !vf.verify && (vf.report != "" || vf.requireSealed || vf.sample != restoreverify.DefaultSample) {
		return errors.New("-report, -sample and -require-sealed need -verify")
	}
	if vf.sample < 1 {
		return errors.New("-sample wants at least 1")
	}
	replay, err := newRestoreRemovals(cfg, vf.withoutLog)
	if err != nil {
		return fmt.Errorf("taskto restore: %w", err)
	}
	var reportOut *os.File
	if vf.report != "" {
		if reportOut, err = createReport(vf.report, cfg.DataDir); err != nil {
			return err
		}
		defer reportOut.Close()
	}
	r, err := openBackup(in, stdin)
	if err != nil {
		discardReport(reportOut)
		return err
	}
	defer r.Close()
	var verifier *restoreverify.Verifier
	if vf.verify {
		verifier = restoreverify.New(restoreverify.Options{Sample: vf.sample, RequireSealed: vf.requireSealed})
	}
	after := func(ctx context.Context, e backup.Extracted) error {
		if verifier != nil {
			if err := verifier.Hook()(ctx, e); err != nil {
				return err
			}
		}
		started := time.Now()
		err := replay.apply(ctx, e)
		if verifier != nil {
			result, counts := replay.step()
			if err != nil {
				result, counts = restoreverify.Fail, nil
			}
			verifier.Record(restoreverify.CodeRemovalsLog, result, time.Since(started), counts)
			verifier.Warn(removals.WarningNoAdmin, int64(replay.res.LeftWithoutAdmin))
		}
		return err
	}
	m, err := backup.RestoreWith(ctx, r, cfg.DataDir, after, unfinishedWork()...)
	var verifyErr error
	if verifier != nil {
		verifyErr = reportVerify(verifier, reportOut, stderr)
	}
	if err != nil {
		return err
	}
	replay.report(stderr)
	fmt.Fprintf(stderr, "taskto restore: restored the backup of %s (version %s) into %s\n",
		m.Created.Format("2006-01-02 15:04:05 UTC"), m.Version, cfg.DataDir)
	if m.Version != version {
		fmt.Fprintf(stderr, "taskto restore: this binary is version %s; on start it brings an older database up to date, and refuses one from a newer version\n", version)
	}
	return verifyErr
}

func reportVerify(v *restoreverify.Verifier, reportOut *os.File, stderr io.Writer) error {
	rep, ran := v.Report()
	if !ran {
		discardReport(reportOut)
		return nil
	}
	for _, s := range rep.Steps {
		fmt.Fprintf(stderr, "taskto restore: verify %s: %s (%d ms)\n", s.Code, s.Result, s.DurationMS)
	}
	for _, w := range rep.Warnings {
		fmt.Fprintf(stderr, "taskto restore: verify warning %s: %d\n", w.Code, w.Count)
	}
	if s, ok := rep.Step(restoreverify.CodeSealedValues); ok && s.Result == restoreverify.Unreadable {
		fmt.Fprintln(stderr, "taskto restore: verify: some sealed values do not open with the restored server.key, so those provider keys, integration secrets and tokens are unreadable until they are set again or the matching server.key is put back")
	}
	if s, ok := rep.Step(restoreverify.CodeRowCounts); ok && s.Result == restoreverify.Skipped {
		fmt.Fprintln(stderr, "taskto restore: verify: the row counts were not compared for every database, because this backup does not carry them")
	}
	var reportErr error
	if reportOut == nil {
		reportErr = rep.Write(stderr)
	} else if err := rep.Write(reportOut); err != nil {
		reportErr = fmt.Errorf("write the report: %w", err)
	} else if err := reportOut.Sync(); err != nil {
		reportErr = fmt.Errorf("write the report: %w", err)
	}
	if reportErr != nil {
		fmt.Fprintf(stderr, "taskto restore: verify: %v\n", reportErr)
	}
	if !rep.OK {
		return errors.Join(errors.New("the restored data did not pass the verification"), reportErr)
	}
	return reportErr
}

func discardReport(f *os.File) {
	if f != nil {
		_ = os.Remove(f.Name())
	}
}

func createReport(file, dataDir string) (*os.File, error) {
	abs, err := filepath.Abs(file)
	if err != nil {
		return nil, err
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(abs))
	if err != nil {
		return nil, fmt.Errorf("the report's directory: %w", err)
	}
	data, err := resolveExisting(dataDir)
	if err != nil {
		return nil, err
	}
	target := filepath.Clean(filepath.Join(parent, filepath.Base(abs)))
	if rel, err := filepath.Rel(data, target); err == nil && filepath.IsLocal(rel) {
		return nil, fmt.Errorf("%s is inside the data directory: write the report somewhere else", file)
	}
	f, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, fs.ErrExist) {
			return nil, fmt.Errorf("%s already exists", file)
		}
		return nil, fmt.Errorf("create the report: %w", err)
	}
	return f, nil
}

func resolveExisting(p string) (string, error) {
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	var rest []string
	for cur := abs; ; {
		resolved, err := filepath.EvalSymlinks(cur)
		if err == nil {
			for i := len(rest) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, rest[i])
			}
			return resolved, nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", err
		}
		next := filepath.Dir(cur)
		if next == cur {
			return abs, nil
		}
		rest = append(rest, filepath.Base(cur))
		cur = next
	}
}

func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	if null, err := os.Stat(os.DevNull); err == nil && os.SameFile(info, null) {
		return false
	}
	return true
}
