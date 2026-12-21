package main

import (
	"context"
	"flag"
	"fmt"
	"math"
	"os"
	"os/signal"
	"syscall"
	"time"

	"taskto.ai/taskto/internal/loadtest"
)

func runRecovery(args []string) error {
	fs := flag.NewFlagSet("taskto-load recovery", flag.ContinueOnError)
	gib := fs.Float64("data-gib", 1, "how much synthetic data to back up, in GiB (1 by default; 10 and 50 are runs a person starts)")
	repo := fs.String("repo", "", "a restic repository made for this run, already initialised and empty of snapshots (default: a temporary local one)")
	passwordFile := fs.String("repo-password-file", "", "with -repo: the file holding its password")
	resticPath := fs.String("restic", "restic", "the restic program")
	bin := fs.String("bin", "bin/taskto", "the server binary to start")
	seed := fs.Uint64("seed", 1, "seed of the synthetic data")
	clients := fs.Int("clients", 8, "concurrent clients of the documents mix that runs before and during the backup")
	duration := fs.Duration("duration", 5*time.Second, "how long the documents mix runs before the backup, for the baseline")
	tail := fs.Duration("rpo-tail", 2*time.Second, "how long the counter keeps being written after the backup, before kill -9")
	ready := fs.Duration("ready-timeout", 5*time.Minute, "how long to wait for /healthz/ready")
	out := fs.String("out", "bin/load/results-recovery.json", "results file")
	commit := fs.String("commit", "", "the commit the server was built from, lowercase hexadecimal, for the results")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if math.IsNaN(*gib) || *gib < 0 || *gib > 1024 {
		return fmt.Errorf("-data-gib: a size from 0 to 1024")
	}
	cfg := loadtest.RecoveryConfig{
		Bin: *bin, Restic: *resticPath, Repo: *repo, RepoPasswordFile: *passwordFile, DataBytes: int64(*gib * (1 << 30)),
		Seed: *seed, Clients: *clients, Duration: *duration, RPOTail: *tail, ReadyTimeout: *ready, Out: *out, Commit: *commit,
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	results, err := loadtest.RunRecovery(ctx, cfg, os.Stderr)
	if results != nil && results.Skipped == "" {
		fmt.Fprintf(os.Stderr, "results written to %s: failed checks %d\n", cfg.Out, len(results.Failures))
	}
	return err
}
