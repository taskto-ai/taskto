package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"taskto.ai/taskto/internal/loadtest"
)

type listFlag []string

func (l *listFlag) String() string     { return strings.Join(*l, " ") }
func (l *listFlag) Set(v string) error { *l = append(*l, v); return nil }

func parseLevels(spec string) ([]int, error) {
	var levels []int
	for _, part := range strings.Split(spec, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil || n < 1 || n > 4096 {
			return nil, fmt.Errorf("-clients: %q is not a number of clients from 1 to 4096", part)
		}
		levels = append(levels, n)
	}
	return levels, nil
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "taskto-load:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("taskto-load", flag.ContinueOnError)
	profile := fs.String("profile", "smoke", "data size: "+strings.Join(loadtest.ProfileNames(), ", "))
	seed := fs.Uint64("seed", 1, "seed of the synthetic data")
	url := fs.String("url", "", "target an existing server instead of starting one")
	credentials := fs.String("credentials-file", "", "with -url: a file with an admin's email on the first line and password on the second")
	bin := fs.String("bin", "bin/taskto", "the server binary to start")
	clients := fs.String("clients", "1,8,32,128", "concurrent clients per level")
	duration := fs.Duration("duration", 0, "time per level (default: the profile's)")
	ratio := fs.Float64("write-ratio", 0.2, "share of writes in the documents mix")
	ready := fs.Duration("ready-timeout", 5*time.Minute, "how long to wait for /healthz/ready")
	out := fs.String("out", "", "results file (default: bin/load/results-<profile>.json)")
	commit := fs.String("commit", "", "the commit the server was built from, for the results (default: this tool's own)")
	var serverFlags listFlag
	fs.Var(&serverFlags, "server-flag", "an extra flag for the server it starts, such as -search-vector-cache=64; repeatable")
	if err := fs.Parse(args); err != nil {
		return err
	}
	p, ok := loadtest.LookupProfile(*profile)
	if !ok {
		return fmt.Errorf("-profile: unknown %q", *profile)
	}
	levels, err := parseLevels(*clients)
	if err != nil {
		return err
	}
	if *url != "" && *credentials == "" {
		return errors.New("-url needs -credentials-file")
	}
	if *url == "" && *credentials != "" {
		return errors.New("-credentials-file is only for -url")
	}
	cfg := loadtest.Config{
		Profile: p, Seed: *seed, URL: *url, CredentialsFile: *credentials, Bin: *bin, ServerFlags: serverFlags,
		Clients: levels, Duration: *duration, WriteRatio: *ratio, ReadyTimeout: *ready, Out: *out, Commit: *commit,
	}
	if cfg.Duration == 0 {
		cfg.Duration = p.LevelDuration
	}
	if cfg.Out == "" {
		cfg.Out = "bin/load/results-" + p.Name + ".json"
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	results, err := loadtest.Run(ctx, cfg, os.Stderr)
	if results != nil {
		fmt.Fprintf(os.Stderr, "results written to %s: isolation probes %d, violations %d\n", cfg.Out, results.Isolation.Attempts, results.Isolation.Violations)
	}
	return err
}
