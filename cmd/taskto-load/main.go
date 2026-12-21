package main

import (
	"context"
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
	serveAsFakeCLI()
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "taskto-load:", err)
		os.Exit(1)
	}
}

func parseRungs(spec string) ([]int, error) {
	var rungs []int
	for _, part := range strings.Split(spec, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(part))
		if err != nil || n < 1 {
			return nil, fmt.Errorf("-search-rungs: %q is not a number of passages", part)
		}
		rungs = append(rungs, n)
	}
	return rungs, nil
}

func check(args []string) error {
	fs := flag.NewFlagSet("taskto-load check", flag.ContinueOnError)
	resultsPath := fs.String("results", "bin/load/results-smoke.json", "the results file of a run")
	limitsPath := fs.String("limits", "cmd/taskto-load/smoke-limits.json", "the limits file")
	recoveryPath := fs.String("recovery", "", "the results file of taskto-load recovery, checked against the limits file's recovery bounds (required when the limits file has them)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	limits, err := loadtest.ReadLimits(*limitsPath)
	if err != nil {
		return err
	}
	results, err := loadtest.ReadResults(*resultsPath)
	if err != nil {
		return err
	}
	violations := loadtest.CheckLimits(results, limits)
	if limits.Recovery != nil {
		recovery, err := loadtest.ReadRecoveryResults(*recoveryPath)
		if err != nil && *recoveryPath != "" {
			return err
		}
		violations = append(violations, loadtest.CheckRecoveryLimits(recovery, limits)...)
	}
	if len(violations) == 0 {
		fmt.Fprintf(os.Stderr, "limits held (provisional: %t)\n", limits.Provisional)
		return nil
	}
	for _, v := range violations {
		fmt.Fprintln(os.Stderr, "limit broken:", v)
	}
	return fmt.Errorf("%d limits broken", len(violations))
}

func run(args []string) error {
	if len(args) > 0 && args[0] == "check" {
		return check(args[1:])
	}
	if len(args) > 0 && args[0] == "recovery" {
		return runRecovery(args[1:])
	}
	fs := flag.NewFlagSet("taskto-load", flag.ContinueOnError)
	profile := fs.String("profile", "smoke", "data size: "+strings.Join(loadtest.ProfileNames(), ", "))
	seed := fs.Uint64("seed", 1, "seed of the synthetic data")
	url := fs.String("url", "", "target an existing server instead of starting one")
	credentials := fs.String("credentials-file", "", "with -url: a file with an admin's email on the first line and password on the second, readable by its owner only")
	workspace := fs.Int64("workspace", 0, "with -url: the id of the workspace to fill")
	allowWrites := fs.Bool("allow-synthetic-writes", false, "with -url: allow the run to create synthetic users, spaces and documents on that server")
	confirm := fs.String("confirm-target", "", "with -url off loopback: the URL's host and port, typed again")
	bin := fs.String("bin", "bin/taskto", "the server binary to start")
	clients := fs.String("clients", "1,8,32,128", "concurrent clients per level")
	duration := fs.Duration("duration", 0, "time per level (default: the profile's)")
	ratio := fs.Float64("write-ratio", 0.2, "share of writes in the documents mix")
	ready := fs.Duration("ready-timeout", 5*time.Minute, "how long to wait for /healthz/ready")
	out := fs.String("out", "", "results file (default: bin/load/results-<profile>.json)")
	commit := fs.String("commit", "", "the commit the server was built from, lowercase hexadecimal, for the results (default: this tool's own)")
	scenario := fs.String("scenario", loadtest.ScenarioDocuments, "the scenario: "+loadtest.ScenarioDocuments+", or "+loadtest.ScenarioCLICaps+" (needs -disposable-host and -agent-entry, and starts a server of its own)")
	disposable := fs.Bool("disposable-host", false, "cli_caps: this machine is thrown away after the run; the scenario runs the server with -cli-workers local-unsafe, where every user's CLI can read the server's data, and is skipped without this flag")
	chat := fs.Bool("chat", false, "chat scenarios: concurrent turns, streams and the server's restart, through a fake model and the real agent runtime (needs -agent-entry and Node.js 22)")
	chatLevels := fs.String("chat-levels", "1,5,10,25,50,100", "with -chat: conversations sending a turn at once, per level")
	chatEvents := fs.Int("chat-events", 30, "with -chat: events the fake model streams in each reply")
	chatDelay := fs.Duration("chat-delay", 100*time.Millisecond, "with -chat: the fake model's pause before each event")
	chatViewers := fs.Int("chat-viewers", 2, "with -chat: passive readers streaming each of 10 shared conversations (0 leaves the streams scenario out)")
	chatReaders := fs.Int("chat-readers", 4, "with -chat: readers each of those conversations is shared with, at least the viewers")
	chatRestart := fs.String("chat-restart", "term,kill", "with -chat: stop the server during a burst of turns with these signals, in order: term, kill, or both (empty leaves the restart out)")
	agentEntry := fs.String("agent-entry", "", "with -chat or -scenario cli_caps: the built agent runtime, agent/dist/index.js")
	search := fs.Bool("search", false, "search scenarios: the corpus ladder of 1k, 10k and 100k passages with full-text latency at 1, 8 and 32 queries, and the access check at every level")
	large := fs.Bool("large", false, "with -search: add the 1M rung")
	rungsSpec := fs.String("search-rungs", "", "with -search: the corpus ladder's rungs in passages, rising, the first at least 100 (default 1000,10000,100000)")
	catchUp := fs.Int("search-catchup", 0, "with -search: commits written for the catch-up time of each rung (default 200)")
	webhookEvents := fs.Int("webhook-events", 0, "webhook backlog scenario: signed events sent through one integration at the route's real limits (10000 is the scenario, 100000 a long manual run; 0 leaves it out)")
	webhookSendTimeout := fs.Duration("webhook-send-timeout", 0, "webhook backlog scenario: the longest the sending may take before the run fails with send_timed_out (default: twice the paced time plus 5 minutes)")
	inboundMessages := fs.Int("inbound-messages", 0, "inbound message backlog scenario: signed WhatsApp deliveries of 50 messages through one integration into an app, counted against the app's records (10000 is the scenario, a larger number a long manual run; 0 leaves it out)")
	var serverFlags listFlag
	fs.Var(&serverFlags, "server-flag", "an extra flag for the server it starts, such as -search-vector-cache=64; repeatable; only its name is recorded in the results")
	if err := fs.Parse(args); err != nil {
		return err
	}
	p, ok := loadtest.LookupProfile(*profile)
	if !ok {
		return fmt.Errorf("-profile: unknown %q", *profile)
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	var levels []int
	if *scenario != loadtest.ScenarioCLICaps || set["clients"] {
		var err error
		if levels, err = parseLevels(*clients); err != nil {
			return err
		}
	}
	if *scenario == loadtest.ScenarioCLICaps && !set["duration"] {
		*duration = 0
	}
	var chatConfig loadtest.ChatConfig
	if *chat {
		chatLevelList, err := parseLevels(*chatLevels)
		if err != nil {
			return fmt.Errorf("-chat-levels: %w", err)
		}
		chatConfig = loadtest.ChatConfig{Enabled: true, Levels: chatLevelList, Events: *chatEvents, Delay: *chatDelay, Viewers: *chatViewers, Readers: *chatReaders}
		if *chatRestart != "" {
			chatConfig.Restarts = strings.Split(*chatRestart, ",")
		}
	}
	cfg := loadtest.Config{
		Profile: p, Seed: *seed, URL: *url, CredentialsFile: *credentials, Workspace: *workspace,
		AllowSyntheticWrites: *allowWrites, ConfirmTarget: *confirm, Bin: *bin, ServerFlags: serverFlags,
		Clients: levels, Duration: *duration, WriteRatio: *ratio, ReadyTimeout: *ready, Out: *out, Commit: *commit,
		Scenario: *scenario, DisposableHost: *disposable, AgentEntry: *agentEntry, Chat: chatConfig,
		WebhookEvents: *webhookEvents, WebhookSendTimeout: *webhookSendTimeout,
		InboundMessages: *inboundMessages,
	}
	if !*search && (*large || *catchUp != 0 || *rungsSpec != "") {
		return fmt.Errorf("-large, -search-rungs and -search-catchup are only for -search")
	}
	if *large && *rungsSpec != "" {
		return fmt.Errorf("-large and -search-rungs name the ladder twice")
	}
	if *search {
		rungs := loadtest.Ladder(*large)
		if *rungsSpec != "" {
			parsed, err := parseRungs(*rungsSpec)
			if err != nil {
				return err
			}
			rungs = parsed
		}
		cfg.Search = loadtest.SearchConfig{Rungs: rungs, CatchUp: *catchUp}
	}
	if err := cfg.Validate(); err != nil {
		return err
	}
	if cfg.Duration == 0 && cfg.Scenario != loadtest.ScenarioCLICaps {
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
