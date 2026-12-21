package loadtest

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

const ResultsFormat = 1

type Config struct {
	Profile         Profile
	Seed            uint64
	URL             string
	CredentialsFile string
	Workspace       int64

	AllowSyntheticWrites bool
	ConfirmTarget        string
	Bin                  string
	ServerFlags          []string
	Clients              []int
	Duration             time.Duration
	WriteRatio           float64
	ReadyTimeout         time.Duration
	ProbeTimeout         time.Duration
	Out                  string
	Commit               string
	Scenario             string
	DisposableHost       bool
	AgentEntry           string
	Chat                 ChatConfig
	Search               SearchConfig
	WebhookEvents        int
	WebhookInterval      time.Duration
	WebhookSendTimeout   time.Duration
	InboundMessages      int
}

const loopbackPublicURL = "-public-url=http://127.0.0.1"

func setsPublicURL(flag string) bool {
	name, _, _ := strings.Cut(strings.TrimLeft(flag, "-"), "=")
	return name == "public-url"
}

func (c Config) serverFlags() []string {
	if c.WebhookEvents == 0 && c.InboundMessages == 0 || slices.ContainsFunc(c.ServerFlags, setsPublicURL) {
		return c.ServerFlags
	}
	return append([]string{loopbackPublicURL}, c.ServerFlags...)
}

func (c Config) webhookBacklog() WebhookBacklog {
	interval := c.WebhookInterval
	if interval == 0 {
		interval = defaultHookInterval
	}
	return WebhookBacklog{Events: c.WebhookEvents, Interval: interval, SendTimeout: c.WebhookSendTimeout, Seed: c.Seed}
}

func (c Config) messageBacklog() MessageBacklog {
	return MessageBacklog{Messages: c.InboundMessages, Interval: defaultHookInterval, Seed: c.Seed}
}

type DataCounts struct {
	Users     int `json:"users"`
	Spaces    int `json:"spaces"`
	Documents int `json:"documents"`
}

type ServerResult struct {
	Started      bool             `json:"started"`
	StartFailure string           `json:"start_failure,omitempty"`
	AgentRuntime bool             `json:"agent_runtime"`
	RSSPeakKiB   int64            `json:"rss_peak_kib"`
	Counters     map[string]int64 `json:"counters"`
}

type Results struct {
	Format    int              `json:"format"`
	Profile   string           `json:"profile"`
	Seed      uint64           `json:"seed"`
	StartedAt string           `json:"started_at"`
	Hardware  Hardware         `json:"hardware"`
	Readiness Readiness        `json:"readiness"`
	Server    ServerResult     `json:"server"`
	Data      DataCounts       `json:"data"`
	Scenarios []ScenarioResult `json:"scenarios"`
	Isolation IsolationResult  `json:"isolation"`
}

func readCredentials(path string) (string, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", "", err
	}
	if runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		return "", "", errors.New("the credentials file is readable by group or others: chmod 600 it")
	}
	scanner := bufio.NewScanner(f)
	var lines []string
	for scanner.Scan() {
		if line := strings.TrimSpace(scanner.Text()); line != "" {
			lines = append(lines, line)
		}
	}
	if len(lines) != 2 {
		return "", "", errors.New("the credentials file must hold the email on the first line and the password on the second")
	}
	return lines[0], lines[1], nil
}

func serverSettings(flags []string) []string {
	names, _ := ServerFlagNames(flags)
	return append([]string{"-insecure-cookies"}, names...)
}

func Run(ctx context.Context, cfg Config, log io.Writer) (*Results, error) {
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	serverFlags, pathPrefix := cfg.withChatFlags(cfg.serverFlags()), ""
	if cfg.Scenario == ScenarioCLICaps {
		if reason := cfg.cliCapsSkip(); reason != "" {
			fmt.Fprintln(log, reason)
			return nil, nil
		}
		fakes, cleanup, err := prepareFakeCLI()
		if err != nil {
			return nil, err
		}
		defer cleanup()
		serverFlags, pathPrefix = cfg.cliCapsServerFlags(), fakes
	}
	if cfg.Chat.Enabled {
		if err := cfg.chatPrerequisites(); err != nil {
			return nil, err
		}
	}
	results := &Results{Format: ResultsFormat, Profile: cfg.Profile.Name, Seed: cfg.Seed, StartedAt: time.Now().UTC().Format(time.RFC3339)}
	var (
		server *Server
		base   = cfg.URL
		probe  = ""
	)
	if cfg.URL == "" {
		var err error
		if server, err = StartServer(ctx, StartOptions{Bin: cfg.Bin, Flags: serverFlags, PathPrefix: pathPrefix}); err != nil {
			var failed *StartError
			if errors.As(err, &failed) {
				results.Server.StartFailure = failed.Reason
				if werr := WriteResults(cfg.Out, results); werr != nil {
					return results, errors.Join(err, werr)
				}
			}
			return results, err
		}
		defer server.Stop()
		base, probe = server.Base, server.DataDir()
		results.Server.Started = true
		results.Server.AgentRuntime = cfg.Chat.Enabled || cfg.Scenario == ScenarioCLICaps
		fmt.Fprintf(log, "started a server on %s\n", base)
	}
	admin, err := NewClient(base, cfg.URL != "")
	if err != nil {
		return nil, err
	}
	if results.Readiness, err = WaitReady(ctx, admin, cfg.ReadyTimeout); err != nil {
		return nil, err
	}
	if len(results.Readiness.Failed) > 0 {
		fmt.Fprintf(log, "the server is ready but %d start task(s) failed: %s; the figures may be incomplete\n", len(results.Readiness.Failed), strings.Join(results.Readiness.Failed, ", "))
	}
	version := ""
	if server != nil {
		version = server.Version
	}
	settings := []string(nil)
	if server != nil {
		settings = serverSettings(serverFlags)
	}
	results.Hardware = ReadHardware(probe, version, cfg.Commit, settings)
	results.Hardware.HardwareOf = hardwareOfServer
	if server == nil {
		results.Hardware.HardwareOf = hardwareOfGenerator
	}

	workspace, err := authenticate(ctx, cfg, server, admin)
	if err != nil {
		return nil, err
	}
	plan := Generate(cfg.Profile, cfg.Seed)
	fmt.Fprintf(log, "filling: %d users, %d spaces\n", len(plan.Users), len(plan.Spaces))
	world, err := Populate(ctx, admin, workspace, plan, cfg.Seed)
	if err != nil {
		return nil, err
	}
	if err := SetupProbe(ctx, world); err != nil {
		return nil, err
	}
	if err := world.Probe.AwaitControls(ctx, cfg.ProbeTimeout); err != nil {
		return nil, err
	}
	results.Data = DataCounts{Users: len(plan.Users), Spaces: len(plan.Spaces), Documents: world.Docs}

	runCtx, stop := context.WithCancel(ctx)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); world.Probe.Run(runCtx) }()
	go func() { defer wg.Done(); results.Server.RSSPeakKiB = samplePeakRSS(runCtx, server) }()
	var scenarioErr error
	var backlog *EventsResult
	var messages *MessagesResult
	if cfg.Scenario == ScenarioCLICaps {
		var scenario ScenarioResult
		scenario, scenarioErr = RunCLICaps(ctx, world, server.DataDir())
		results.Scenarios = append(results.Scenarios, scenario)
	} else {
		results.Scenarios = append(results.Scenarios, RunDocuments(ctx, world, cfg.Clients, cfg.Duration, cfg.WriteRatio, cfg.Seed))
		if cfg.WebhookEvents > 0 && ctx.Err() == nil {
			fmt.Fprintf(log, "webhook backlog: %d events through one integration at the route's limits\n", cfg.WebhookEvents)
			scenario := RunWebhookBacklog(ctx, admin, workspace, cfg.webhookBacklog())
			backlog = scenario.Events
			results.Scenarios = append(results.Scenarios, scenario)
		}
		if cfg.InboundMessages > 0 && ctx.Err() == nil {
			fmt.Fprintf(log, "inbound messages: %d messages through one integration into an app at the route's limits\n", cfg.InboundMessages)
			scenario := RunMessageBacklog(ctx, admin, workspace, cfg.messageBacklog())
			messages = scenario.Messages
			results.Scenarios = append(results.Scenarios, scenario)
		}
	}
	var chat *ChatResult
	if cfg.Chat.Enabled && ctx.Err() == nil {
		fmt.Fprintf(log, "chat: %v conversations at once, then streams and restarts\n", cfg.Chat.Levels)
		scenario := RunChat(ctx, world, server, cfg)
		chat = scenario.Chat
		results.Scenarios = append(results.Scenarios, scenario)
	}
	var search *SearchResult
	if len(cfg.Search.Rungs) > 0 && ctx.Err() == nil {
		fmt.Fprintf(log, "search: ladder of %d rungs over %d spaces\n", len(cfg.Search.Rungs), cfg.Search.spaces())
		env := SearchEnv{Seed: cfg.Seed, Duration: cfg.Duration, LocalServer: server != nil, ServerFlags: cfg.serverFlags()}
		if server != nil {
			env.RSS = server.RSSKiB
		}
		scenario := RunSearch(ctx, admin, workspace, cfg.Search, env)
		search = scenario.Search
		results.Scenarios = append(results.Scenarios, scenario)
	}
	stop()
	wg.Wait()
	world.Probe.Round(ctx)
	results.Isolation = world.Probe.Result()
	results.Server.Counters = serverCounters(ctx, admin, workspace)

	if err := WriteResults(cfg.Out, results); err != nil {
		return results, err
	}
	if err := errors.Join(scenarioErr, results.Isolation.Err(), ctx.Err(), backlog.Err(), messages.Err(), chat.Err(), search.Err()); err != nil {
		return results, err
	}
	return results, nil
}

func authenticate(ctx context.Context, cfg Config, server *Server, admin *Client) (int64, error) {
	if server == nil {
		email, password, err := readCredentials(cfg.CredentialsFile)
		if err != nil {
			return 0, err
		}
		return Login(ctx, admin, email, password, cfg.Workspace)
	}
	email, password, err := SetupOwner(ctx, admin, server.SetupToken)
	if err != nil {
		return 0, err
	}
	return Login(ctx, admin, email, password, 0)
}

func samplePeakRSS(ctx context.Context, server *Server) int64 {
	if server == nil {
		return 0
	}
	var peak int64
	for {
		peak = max(peak, server.RSSKiB())
		select {
		case <-ctx.Done():
			return peak
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func serverCounters(ctx context.Context, admin *Client, workspace int64) map[string]int64 {
	counters := map[string]int64{}
	var body map[string]any
	if reply := admin.Do(ctx, "GET", fmt.Sprintf("/api/workspaces/%d/capacity/load", workspace), nil, &body); !reply.OK() {
		return counters
	}
	for key, value := range body {
		if n, ok := value.(float64); ok && codePattern.MatchString(key) {
			counters[key] = int64(n)
		}
	}
	return counters
}

func WriteResults(path string, results *Results) error { return WriteJSON(path, results) }

func WriteJSON(path string, results any) error {
	raw, err := json.MarshalIndent(results, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	return os.WriteFile(path, append(raw, '\n'), 0o600)
}
