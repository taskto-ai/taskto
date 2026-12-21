package loadtest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	ScenarioDocuments = "documents"
	ScenarioCLICaps   = "cli_caps"

	cliCapsUsers         = 20
	cliCapsTurnsPerUser  = 4
	cliCapsTurnMS        = 2500
	cliCapsMaxRunning    = 8
	cliCapsMaxPerAccount = 3
	cliCapsAnswerTimeout = 3 * time.Minute
	cliCapsLoginTimeout  = 30 * time.Second
	fakeLoginCode        = "fake-code-0000"
	GaugePeakPrefix      = "peak-"
)

var cliCapsOwnedFlags = []string{"-agent", "-agent-entry", "-cli-workers"}

type CLICapsResult struct {
	Users          int            `json:"users"`
	Turns          int            `json:"turns"`
	Accepted       int            `json:"accepted"`
	Refused        int            `json:"refused"`
	RefusedCodes   map[string]int `json:"refused_codes"`
	Completed      int            `json:"completed"`
	Failed         int            `json:"failed"`
	Lost           int            `json:"lost"`
	TurnMS         int            `json:"turn_ms"`
	PeakRunning    int            `json:"peak_running"`
	PeakPerAccount int            `json:"peak_per_account"`
	MaxRunning     int            `json:"max_running"`
	MaxPerAccount  int            `json:"max_per_account"`
}

func (c Config) validateCLICaps(flagNames []string) error {
	if c.URL != "" {
		return errors.New("-scenario cli_caps starts a server of its own: it can't target -url")
	}
	if !c.DisposableHost {
		return nil
	}
	if c.AgentEntry == "" {
		return errors.New("-scenario cli_caps needs -agent-entry, the built agent runtime (agent/dist/index.js)")
	}
	if c.Profile.Users < cliCapsUsers {
		return fmt.Errorf("-scenario cli_caps needs a profile of at least %d users", cliCapsUsers)
	}
	for _, name := range flagNames {
		if slices.Contains(cliCapsOwnedFlags, name) {
			return fmt.Errorf("-server-flag: %s is set by the scenario", name)
		}
	}
	return nil
}

func (c Config) cliCapsSkip() string {
	switch {
	case runtime.GOOS == "windows":
		return "skipping cli_caps: it runs fake CLIs as unix programs"
	case !c.DisposableHost:
		return "skipping cli_caps: it runs the server with -cli-workers local-unsafe, which lets every user's CLI read the server's data; pass -disposable-host only on a machine that is thrown away after the run"
	}
	return ""
}

func (c Config) cliCapsServerFlags() []string {
	return append(slices.Clone(c.ServerFlags), "-agent", "-agent-entry="+c.AgentEntry, "-cli-workers=local-unsafe")
}

func prepareFakeCLI() (string, func(), error) {
	exe, err := os.Executable()
	if err != nil {
		return "", nil, err
	}
	dir, err := os.MkdirTemp("", "taskto-load-cli-")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	if err := os.Symlink(exe, filepath.Join(dir, "claude")); err != nil {
		cleanup()
		return "", nil, err
	}
	return dir, cleanup, nil
}

func connectCLI(ctx context.Context, c *Client) error {
	if reply := c.Do(ctx, "POST", "/api/me/cli-accounts/claude/login", map[string]any{}, nil); !reply.OK() {
		return reply.Err("cli login")
	}
	if reply := c.Do(ctx, "POST", "/api/me/cli-accounts/claude/login/code", map[string]string{"code": fakeLoginCode}, nil); !reply.OK() {
		return reply.Err("cli login code")
	}
	deadline := time.Now().Add(cliCapsLoginTimeout)
	for time.Now().Before(deadline) {
		var list struct {
			Accounts []struct {
				CLI   string `json:"cli"`
				State string `json:"state"`
			} `json:"accounts"`
		}
		if reply := c.Do(ctx, "GET", "/api/me/cli-accounts", nil, &list); reply.OK() {
			for _, a := range list.Accounts {
				if a.CLI == "claude" && a.State == "connected" {
					return nil
				}
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
	return errors.New("a synthetic user's fake CLI account did not connect in time")
}

func configureFakeCLIs(dataDir, gaugeDir string, accounts int) error {
	dirs, err := filepath.Glob(filepath.Join(dataDir, "cli", "h*", "config", "claude"))
	if err != nil {
		return err
	}
	if len(dirs) != accounts {
		return fmt.Errorf("found %d fake CLI accounts, want %d", len(dirs), accounts)
	}
	scenario, err := json.Marshal(map[string]any{"sleep_ms": cliCapsTurnMS, "gauge_dir": gaugeDir})
	if err != nil {
		return err
	}
	for _, dir := range dirs {
		if err := os.WriteFile(filepath.Join(dir, "scenario.json"), scenario, 0o600); err != nil {
			return err
		}
	}
	return nil
}

func readGauge(dir string) (running, perAccount int, err error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return 0, 0, err
	}
	defer root.Close()
	files, err := fs.Glob(root.FS(), GaugePeakPrefix+"*")
	if err != nil {
		return 0, 0, err
	}
	for _, file := range files {
		raw, err := root.ReadFile(file)
		if err != nil {
			return 0, 0, err
		}
		var all, own int
		if _, err := fmt.Sscanf(string(raw), "%d %d", &all, &own); err != nil {
			return 0, 0, errors.New("a gauge file of the fake CLI is malformed")
		}
		running, perAccount = max(running, all), max(perAccount, own)
	}
	return running, perAccount, nil
}

func (r CLICapsResult) Err() error {
	var problems []string
	if r.Lost > 0 {
		problems = append(problems, fmt.Sprintf("%d turns were lost", r.Lost))
	}
	if r.Accepted+r.Refused != r.Turns || r.Completed+r.Failed+r.Lost != r.Accepted {
		problems = append(problems, "the turns do not add up")
	}
	if r.PeakRunning > r.MaxRunning || r.PeakPerAccount > r.MaxPerAccount {
		problems = append(problems, fmt.Sprintf("the caps were exceeded: %d running, %d on one account", r.PeakRunning, r.PeakPerAccount))
	}
	if r.Completed == 0 || r.PeakRunning < r.MaxRunning || r.PeakPerAccount < r.MaxPerAccount {
		problems = append(problems, "the run never reached the caps, so it proves nothing")
	}
	if len(problems) > 0 {
		return errors.New("cli_caps: " + strings.Join(problems, "; "))
	}
	return nil
}

type capsTurn struct {
	user   *Actor
	conv   int64
	prompt string
}

type capsOutcome struct {
	send     Op
	refused  bool
	answered bool
	failed   bool
	turn     Op
}

func (w *World) transcript(ctx context.Context, c *Client, conv int64, prompt string) (answered, replied bool) {
	var messages struct {
		Messages []struct {
			Role string `json:"role"`
			Text string `json:"text"`
		} `json:"messages"`
	}
	if reply := c.Do(ctx, "GET", w.path("/conversations/", conv, "/messages"), nil, &messages); !reply.OK() {
		return false, false
	}
	for _, m := range messages.Messages {
		if m.Role == "assistant" && m.Text != "" {
			replied = true
			answered = answered || strings.Contains(m.Text, prompt)
		}
	}
	return answered, replied
}

func (w *World) driveTurn(ctx context.Context, t capsTurn, start <-chan struct{}) capsOutcome {
	<-start
	reply := t.user.Client.Do(ctx, "POST", w.path("/conversations/", t.conv, "/messages"), map[string]string{"content": t.prompt}, nil)
	out := capsOutcome{send: Op{Kind: "send", Elapsed: reply.Elapsed, Status: reply.Status, Code: reply.Code}}
	if reply.Status != 202 {
		out.refused = true
		return out
	}
	began := time.Now()
	answerCtx, cancel := context.WithTimeout(ctx, cliCapsAnswerTimeout)
	defer cancel()
	for {
		if answered, _ := w.transcript(answerCtx, t.user.Client, t.conv, t.prompt); answered {
			out.answered = true
			out.turn = Op{Kind: "turn", Elapsed: time.Since(began), Status: 200}
			return out
		}
		select {
		case <-answerCtx.Done():
			_, out.failed = w.transcript(ctx, t.user.Client, t.conv, t.prompt)
			out.turn = Op{Kind: "turn", Elapsed: time.Since(began), Code: "timeout"}
			return out
		case <-time.After(400 * time.Millisecond):
		}
	}
}

func (w *World) driveTurns(ctx context.Context, turns []capsTurn) []capsOutcome {
	outcomes := make([]capsOutcome, len(turns))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i, t := range turns {
		wg.Add(1)
		go func() {
			defer wg.Done()
			outcomes[i] = w.driveTurn(ctx, t, start)
		}()
	}
	close(start)
	wg.Wait()
	return outcomes
}

func (w *World) startConversations(ctx context.Context, users []*Actor) ([]capsTurn, error) {
	turns := make([]capsTurn, len(users)*cliCapsTurnsPerUser)
	err := each(ctx, len(turns), 8, func(i int) error {
		user := users[i/cliCapsTurnsPerUser]
		var conv created
		body := map[string]any{"title": syntheticName("Turn"), "model": map[string]string{"provider": "cli-claude", "model_id": "default"}}
		if reply := user.Client.Do(ctx, "POST", w.path("/conversations"), body, &conv); !reply.OK() {
			return reply.Err("conversation")
		}
		turns[i] = capsTurn{user: user, conv: conv.ID, prompt: fmt.Sprintf("loadturn-%02d-%d", i/cliCapsTurnsPerUser, i%cliCapsTurnsPerUser)}
		return nil
	})
	return turns, err
}

func RunCLICaps(ctx context.Context, w *World, dataDir string) (ScenarioResult, error) {
	result := ScenarioResult{Name: ScenarioCLICaps}
	gauge, err := os.MkdirTemp("", "taskto-load-gauge-")
	if err != nil {
		return result, err
	}
	defer os.RemoveAll(gauge)
	users := w.Users[:cliCapsUsers]
	if err := each(ctx, len(users), 8, func(i int) error { return connectCLI(ctx, users[i].Client) }); err != nil {
		return result, err
	}
	if err := configureFakeCLIs(dataDir, gauge, len(users)); err != nil {
		return result, err
	}
	turns, err := w.startConversations(ctx, users)
	if err != nil {
		return result, err
	}
	began := time.Now()
	outcomes := append(w.driveTurns(ctx, turns[:cliCapsTurnsPerUser]), w.driveTurns(ctx, turns[cliCapsTurnsPerUser:])...)
	elapsed := time.Since(began)

	caps := CLICapsResult{Users: len(users), Turns: len(turns), RefusedCodes: map[string]int{}, TurnMS: cliCapsTurnMS, MaxRunning: cliCapsMaxRunning, MaxPerAccount: cliCapsMaxPerAccount}
	var sends, answers []Op
	for _, o := range outcomes {
		sends = append(sends, o.send)
		switch {
		case o.refused:
			caps.Refused++
			caps.RefusedCodes[CleanCode(o.send.Code)]++
		case o.answered:
			caps.Accepted++
			caps.Completed++
			answers = append(answers, o.turn)
		case o.failed:
			caps.Accepted++
			caps.Failed++
			answers = append(answers, o.turn)
		default:
			caps.Accepted++
			caps.Lost++
			answers = append(answers, o.turn)
		}
	}
	if caps.PeakRunning, caps.PeakPerAccount, err = readGauge(gauge); err != nil {
		return result, err
	}
	level := LevelResult{Clients: len(turns), DurationMS: elapsed.Milliseconds(), Ops: map[string]OpStats{"send": Summarize(sends, elapsed)}}
	if len(answers) > 0 {
		level.Ops["turn"] = Summarize(answers, elapsed)
	}
	result.Levels = []LevelResult{level}
	result.CLICaps = &caps
	return result, caps.Err()
}
