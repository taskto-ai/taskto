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

	"taskto.ai/taskto/internal/backup"
	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/restoreverify"
)

const (
	backupUsage  = "usage: taskto backup [-config file] [-data-dir dir] [-uncompressed] FILE|-"
	restoreUsage = "usage: taskto restore [-config file] [-data-dir dir] [-verify [-report FILE] [-sample N] [-require-sealed]] FILE|-"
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
		fmt.Fprintf(stderr, "taskto backup: skipped %s: not a regular file or directory\n", p)
	}
	fmt.Fprintf(stderr, "taskto backup: %s: %d databases (%s) and %d other files\n",
		cfg.DataDir, len(res.Databases), strings.Join(res.Databases, ", "), res.Files)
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
}

func runRestore(ctx context.Context, args []string, getenv func(string) string, stdin io.Reader, stderr io.Writer) error {
	var vf verifyFlags
	cfg, in, err := commandConfig("restore", restoreUsage, args, getenv, stderr, func(fs *flag.FlagSet) {
		fs.BoolVar(&vf.verify, "verify", false, "check the restored data (integrity, row counts, a sample of spaces, sealed values) and time each step")
		fs.StringVar(&vf.report, "report", "", "with -verify, write the JSON report to this new file instead of standard error")
		fs.IntVar(&vf.sample, "sample", restoreverify.DefaultSample, "with -verify, how many spaces' repositories to check")
		fs.BoolVar(&vf.requireSealed, "require-sealed", false, "with -verify, exit non-zero when a sealed value does not open with the restored server.key")
	})
	if err != nil {
		return err
	}
	if !vf.verify && (vf.report != "" || vf.requireSealed || vf.sample != restoreverify.DefaultSample) {
		return errors.New("-report, -sample and -require-sealed need -verify")
	}
	if vf.sample < 1 {
		return errors.New("-sample wants at least 1")
	}
	if vf.report != "" {
		if _, err := os.Lstat(vf.report); err == nil {
			return fmt.Errorf("%s already exists", vf.report)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	r := stdin
	if in != "-" {
		f, err := os.Open(in)
		if err != nil {
			return err
		}
		defer f.Close()
		r = f
	}
	var verifier *restoreverify.Verifier
	var after backup.After
	if vf.verify {
		verifier = restoreverify.New(restoreverify.Options{Sample: vf.sample, RequireSealed: vf.requireSealed})
		after = verifier.Hook()
	}
	m, err := backup.RestoreWith(ctx, r, cfg.DataDir, after)
	var verifyErr error
	if verifier != nil {
		verifyErr = reportVerify(verifier, vf.report, stderr)
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(stderr, "taskto restore: restored the backup of %s (version %s) into %s\n",
		m.Created.Format("2006-01-02 15:04:05 UTC"), m.Version, cfg.DataDir)
	if m.Version != version {
		fmt.Fprintf(stderr, "taskto restore: this binary is version %s; on start it brings an older database up to date, and refuses one from a newer version\n", version)
	}
	return verifyErr
}

func reportVerify(v *restoreverify.Verifier, reportFile string, stderr io.Writer) error {
	rep, ran := v.Report()
	if !ran {
		return nil
	}
	if err := writeReport(rep, reportFile, stderr); err != nil {
		return err
	}
	for _, s := range rep.Steps {
		fmt.Fprintf(stderr, "taskto restore: verify %s: %s (%d ms)\n", s.Code, s.Result, s.DurationMS)
	}
	if s, ok := rep.Step(restoreverify.CodeSealedValues); ok && s.Result == restoreverify.Unreadable {
		fmt.Fprintln(stderr, "taskto restore: verify: some sealed values do not open with the restored server.key, so those provider keys, integration secrets and tokens are unreadable until they are set again or the matching server.key is put back")
	}
	if s, ok := rep.Step(restoreverify.CodeRowCounts); ok && s.Result == restoreverify.Skipped {
		fmt.Fprintln(stderr, "taskto restore: verify: the row counts were not compared, because this backup carries none")
	}
	if !rep.OK {
		return errors.New("the restored data did not pass the verification")
	}
	return nil
}

func writeReport(rep restoreverify.Report, file string, stderr io.Writer) error {
	if file == "" {
		return rep.Write(stderr)
	}
	f, err := os.OpenFile(filepath.Clean(file), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("write the report: %w", err)
	}
	err = rep.Write(f)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("write the report: %w", err)
	}
	return nil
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
