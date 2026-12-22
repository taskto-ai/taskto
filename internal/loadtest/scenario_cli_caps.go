package loadtest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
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
	GaugeRunPrefix       = "run-"
	FakeCLIName          = "claude"
	cliCapsCLITool       = "cli_turn"
	codeTurnFailed       = "turn_failed"
	codeTurnLost         = "timeout"
	codeSendUnexpected   = "unexpected_status"
	failureOther         = "other"
)

var turnFailures = []struct{ text, code string }{
	{"SQLITE_BUSY", "database_busy"},
	{"database is locked", "database_busy"},
	{"the database is busy", "database_busy"},
	{"the CLI worker refused the turn", "worker_refused"},
	{"the server is unreachable", "server_unreachable"},
	{"ended without an answer", "no_answer"},
	{"internal error", "internal"},
	{"usage limit", "usage_limit"},
	{"sign in", "login_required"},
	{"not available in this conversation yet", "tools_not_ready"},
	{"turn failed", "cli_failed"},
}

func turnFailureCode(text string) string {
	for _, f := range turnFailures {
		if strings.Contains(text, f.text) {
			return f.code
		}
	}
	return failureOther
}

var cliCapsOwnedFlags = []string{"-agent", "-agent-entry", "-cli-workers"}

type CLICapsResult struct {
	Users          int            `json:"users"`
	Turns          int            `json:"turns"`
	Accepted       int            `json:"accepted"`
	Refused        int            `json:"refused"`
	RefusedCodes   map[string]int `json:"refused_codes"`
	SendFailed     int            `json:"send_failed"`
	SendFailedCode map[string]int `json:"send_failed_codes"`
	Completed      int            `json:"completed"`
	Failed         int            `json:"failed"`
	FailedCodes    map[string]int `json:"failed_codes"`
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
	if c.WebhookEvents > 0 {
		return errors.New("-webhook-events does not apply to -scenario cli_caps")
	}
	if len(c.Clients) > 0 || c.Duration != 0 {
		return errors.New("-clients and -duration do not apply to -scenario cli_caps")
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
	return append(slices.Clone(c.serverFlags()), "-agent", "-agent-entry="+c.AgentEntry, "-cli-workers=local-unsafe")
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
	if err := os.Symlink(exe, filepath.Join(dir, FakeCLIName)); err != nil {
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

type gaugeReading struct {
	running    int
	perAccount int
	stale      int
}

func readGauge(dir string) (gaugeReading, error) {
	var reading gaugeReading
	root, err := os.OpenRoot(dir)
	if err != nil {
		return reading, err
	}
	defer root.Close()
	files, err := fs.Glob(root.FS(), GaugePeakPrefix+"*")
	if err != nil {
		return reading, err
	}
	if len(files) == 0 {
		return reading, errors.New("no fake CLI wrote a gauge file: none started a turn, or the gauge directory could not be written")
	}
	for _, file := range files {
		raw, err := root.ReadFile(file)
		if err != nil {
			return reading, err
		}
		var all, own int
		if _, err := fmt.Sscanf(string(raw), "%d %d", &all, &own); err != nil {
			return reading, errors.New("a gauge file of the fake CLI is malformed")
		}
		reading.running, reading.perAccount = max(reading.running, all), max(reading.perAccount, own)
	}
	left, err := fs.Glob(root.FS(), GaugeRunPrefix+"*")
	if err != nil {
		return reading, err
	}
	reading.stale = len(left)
	return reading, nil
}

func (r CLICapsResult) Err() error {
	var problems []string
	if r.Lost > 0 {
		problems = append(problems, fmt.Sprintf("%d turns were lost", r.Lost))
	}
	if r.Accepted+r.Refused+r.SendFailed != r.Turns || r.Completed+r.Failed+r.Lost != r.Accepted || codeTotal(r.FailedCodes) != r.Failed {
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

func (r CLICapsResult) TurnsErr() error {
	var problems []string
	if r.Failed > 0 {
		problems = append(problems, fmt.Sprintf("%s: %d accepted turns ended with an error (%s)", codeTurnFailed, r.Failed, codeList(r.FailedCodes)))
	}
	if r.SendFailed > 0 {
		problems = append(problems, fmt.Sprintf("send_failed: %d turns could not be sent", r.SendFailed))
	}
	if len(problems) > 0 {
		return errors.New("cli_caps: " + strings.Join(problems, "; "))
	}
	return nil
}

func codeTotal(counts map[string]int) int {
	n := 0
	for _, c := range counts {
		n += c
	}
	return n
}

func codeList(counts map[string]int) string {
	parts := make([]string, 0, len(counts))
	for _, code := range slices.Sorted(maps.Keys(counts)) {
		parts = append(parts, fmt.Sprintf("%s %d", code, counts[code]))
	}
	return strings.Join(parts, ", ")
}

type capsTurn struct {
	user   *Actor
	conv   int64
	prompt string
}

type capsOutcome struct {
	send       Op
	refused    bool
	sendFailed bool
	answered   bool
	failed     bool
	reason     string
	turn       Op
}

type transcriptMessage struct {
	Role string `json:"role"`
	Text string `json:"text"`
}

type transcriptEntry struct {
	Model []struct {
		Role     string          `json:"role"`
		ToolName string          `json:"toolName"`
		IsError  bool            `json:"isError"`
		Content  json.RawMessage `json:"content"`
	} `json:"model"`
}

func contentText(raw json.RawMessage) string {
	var parts []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) == nil {
		texts := make([]string, 0, len(parts))
		for _, p := range parts {
			texts = append(texts, p.Text)
		}
		return strings.Join(texts, "\n")
	}
	var text string
	_ = json.Unmarshal(raw, &text)
	return text
}

func answeredIn(messages []transcriptMessage, prompt string) bool {
	for _, m := range messages {
		if m.Role == "assistant" && strings.Contains(m.Text, prompt) {
			return true
		}
	}
	return false
}

func failedIn(entries []transcriptEntry) (string, bool) {
	for _, e := range entries {
		for _, m := range e.Model {
			if m.Role == "toolResult" && m.ToolName == cliCapsCLITool && m.IsError {
				return turnFailureCode(contentText(m.Content)), true
			}
		}
	}
	return "", false
}

func (w *World) turnState(ctx context.Context, c *Client, conv int64, prompt string) (answered bool, reason string, failed bool) {
	var messages struct {
		Messages []transcriptMessage `json:"messages"`
	}
	if reply := c.Do(ctx, "GET", w.path("/conversations/", conv, "/messages"), nil, &messages); reply.OK() && answeredIn(messages.Messages, prompt) {
		return true, "", false
	}
	var page struct {
		Entries []transcriptEntry `json:"entries"`
	}
	if reply := c.Do(ctx, "GET", w.path("/conversations/", conv, "/entries?limit=100"), nil, &page); reply.OK() {
		reason, failed := failedIn(page.Entries)
		return false, reason, failed
	}
	return false, "", false
}

func refusal(reply Reply) bool {
	return reply.Status >= 400 && reply.Status < 500 && !strings.HasPrefix(reply.Code, "http_") && reply.Code != ""
}

func (w *World) driveTurn(ctx context.Context, t capsTurn, start <-chan struct{}, wait time.Duration) capsOutcome {
	<-start
	reply := t.user.Client.Do(ctx, "POST", w.path("/conversations/", t.conv, "/messages"), map[string]string{"content": t.prompt}, nil)
	out := capsOutcome{send: Op{Kind: "send", Elapsed: reply.Elapsed, Status: reply.Status, Code: reply.Code}}
	switch {
	case reply.Status == 202:
	case refusal(reply):
		out.refused = true
		return out
	default:
		out.sendFailed = true
		if reply.Code == "" {
			out.send.Code = codeSendUnexpected
		}
		return out
	}
	began := time.Now()
	answerCtx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	for {
		answered, reason, failed := w.turnState(answerCtx, t.user.Client, t.conv, t.prompt)
		switch {
		case answered:
			out.answered = true
			out.turn = Op{Kind: "turn", Elapsed: time.Since(began), Status: 200}
			return out
		case failed:
			out.failed, out.reason = true, reason
			out.turn = Op{Kind: "turn", Elapsed: time.Since(began), Code: codeTurnFailed}
			return out
		}
		select {
		case <-answerCtx.Done():
			out.turn = Op{Kind: "turn", Elapsed: time.Since(began), Code: codeTurnLost}
			return out
		case <-time.After(400 * time.Millisecond):
		}
	}
}

func (w *World) driveTurns(ctx context.Context, turns []capsTurn, wait time.Duration) []capsOutcome {
	outcomes := make([]capsOutcome, len(turns))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i, t := range turns {
		wg.Add(1)
		go func() {
			defer wg.Done()
			outcomes[i] = w.driveTurn(ctx, t, start, wait)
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
	first := w.driveTurns(ctx, turns[:cliCapsTurnsPerUser], cliCapsAnswerTimeout)
	rest := w.driveTurns(ctx, turns[cliCapsTurnsPerUser:], cliCapsAnswerTimeout)
	outcomes := append(first, rest...)
	elapsed := time.Since(began)

	caps := CLICapsResult{Users: len(users), Turns: len(turns), RefusedCodes: map[string]int{}, SendFailedCode: map[string]int{}, FailedCodes: map[string]int{}, TurnMS: cliCapsTurnMS, MaxRunning: cliCapsMaxRunning, MaxPerAccount: cliCapsMaxPerAccount}
	var sends, answers []Op
	for _, o := range outcomes {
		sends = append(sends, o.send)
		switch {
		case o.refused:
			caps.Refused++
			caps.RefusedCodes[CleanCode(o.send.Code)]++
		case o.sendFailed:
			caps.SendFailed++
			caps.SendFailedCode[CleanCode(o.send.Code)]++
		case o.answered:
			caps.Accepted++
			caps.Completed++
			answers = append(answers, o.turn)
		case o.failed:
			caps.Accepted++
			caps.Failed++
			caps.FailedCodes[o.reason]++
			answers = append(answers, o.turn)
		default:
			caps.Accepted++
			caps.Lost++
			answers = append(answers, o.turn)
		}
	}
	reading, gaugeErr := readGauge(gauge)
	caps.PeakRunning, caps.PeakPerAccount = reading.running, reading.perAccount
	if gaugeErr == nil && reading.stale > 0 {
		gaugeErr = fmt.Errorf("gauge_stale: %d fake turns left their running file behind, which would inflate the peaks", reading.stale)
	}
	level := LevelResult{Clients: len(turns), DurationMS: elapsed.Milliseconds(), Ops: map[string]OpStats{"send": Summarize(sends, elapsed)}}
	if len(answers) > 0 {
		level.Ops["turn"] = Summarize(answers, elapsed)
	}
	result.Levels = []LevelResult{level}
	result.CLICaps = &caps
	return result, errors.Join(caps.Err(), caps.TurnsErr(), gaugeErr)
}
