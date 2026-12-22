package loadtest

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func capsConfig(mutate func(*Config)) Config {
	profile, _ := LookupProfile("small")
	cfg := Config{Profile: profile, Scenario: ScenarioCLICaps, DisposableHost: true, AgentEntry: "/agent/index.js"}
	mutate(&cfg)
	return cfg
}

func TestCLICapsNeedsWhatItRunsOn(t *testing.T) {
	smoke, _ := LookupProfile("smoke")
	for name, cfg := range map[string]Config{
		"a target":            capsConfig(func(c *Config) { c.URL = "http://127.0.0.1:1" }),
		"no agent":            capsConfig(func(c *Config) { c.AgentEntry = "" }),
		"too few users":       capsConfig(func(c *Config) { c.Profile = smoke }),
		"its own worker flag": capsConfig(func(c *Config) { c.ServerFlags = []string{"-cli-workers=container"} }),
		"its own agent flag":  capsConfig(func(c *Config) { c.ServerFlags = []string{"-agent"} }),
		"another scenario":    capsConfig(func(c *Config) { c.Scenario = "other" }),
		"clients":             capsConfig(func(c *Config) { c.Clients = []int{8} }),
		"a duration":          capsConfig(func(c *Config) { c.Duration = time.Minute }),
		"webhook events":      capsConfig(func(c *Config) { c.WebhookEvents = 100 }),
		"chat": capsConfig(func(c *Config) {
			c.Chat = ChatConfig{Enabled: true, Levels: []int{1}, Events: 20, Delay: time.Millisecond}
		}),
		"webhook events on a host that is not disposable": capsConfig(func(c *Config) { c.DisposableHost, c.AgentEntry, c.WebhookEvents = false, "", 100 }),
	} {
		if err := cfg.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := capsConfig(func(*Config) {}).Validate(); err != nil {
		t.Fatal(err)
	}
	documents := capsConfig(func(c *Config) { c.Scenario = ScenarioDocuments })
	if err := documents.Validate(); err == nil {
		t.Fatal("the disposable-host flag was accepted for the documents scenario")
	}
}

func TestCLICapsWithoutDisposableHostStartsNothing(t *testing.T) {
	cfg := capsConfig(func(c *Config) { c.DisposableHost, c.AgentEntry, c.Bin = false, "", "/does/not/exist" })
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}
	var log bytes.Buffer
	results, err := Run(context.Background(), cfg, &log)
	if results != nil || err != nil {
		t.Fatalf("results %v, err %v", results, err)
	}
	if !strings.Contains(log.String(), "skipping cli_caps") || !strings.Contains(log.String(), "-disposable-host") {
		t.Fatalf("log %q", log.String())
	}
}

func TestCLICapsServerFlagsAreRecordedByNameOnly(t *testing.T) {
	cfg := capsConfig(func(c *Config) { c.ServerFlags = []string{"-unsafe-privileged-agents"} })
	flags := cfg.cliCapsServerFlags()
	if len(cfg.ServerFlags) != 1 {
		t.Fatal("the scenario's flags were added to the caller's list")
	}
	names := serverSettings(flags)
	for _, want := range []string{"-agent", "-agent-entry", "-cli-workers", "-unsafe-privileged-agents"} {
		found := false
		for _, name := range names {
			found = found || name == want
		}
		if !found {
			t.Errorf("%s is not in %v", want, names)
		}
	}
	for _, name := range names {
		if strings.ContainsAny(name, "/=") {
			t.Errorf("a value reached the settings: %q", name)
		}
	}
}

func TestReadGaugeTakesThePeakOfEveryTurn(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{"peak-1-1": "3 1", "peak-2-1": "8 3", "peak-3-1": "5 2"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	reading, err := readGauge(dir)
	if err != nil || reading.running != 8 || reading.perAccount != 3 || reading.stale != 0 {
		t.Fatalf("reading %+v, err %v", reading, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "run-aa-1"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if reading, err = readGauge(dir); err != nil || reading.stale != 1 {
		t.Fatalf("a file left by a killed turn was not reported: %+v, err %v", reading, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "peak-4-1"), []byte("many"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readGauge(dir); err == nil {
		t.Fatal("a malformed gauge file was accepted")
	}
}

func TestReadGaugeNamesTheCauseWhenNothingWasWritten(t *testing.T) {
	_, err := readGauge(t.TempDir())
	if err == nil || !strings.Contains(err.Error(), "no fake CLI wrote a gauge file") {
		t.Fatalf("err %v", err)
	}
}

func TestCLICapsResultFailsWhenTheCapsBreakOrAreNeverReached(t *testing.T) {
	good := CLICapsResult{Turns: 80, Accepted: 78, Refused: 2, Completed: 78, PeakRunning: 8, PeakPerAccount: 3, MaxRunning: 8, MaxPerAccount: 3}
	if err := good.Err(); err != nil {
		t.Fatal(err)
	}
	if err := good.TurnsErr(); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*CLICapsResult){
		"a ninth turn":         func(r *CLICapsResult) { r.PeakRunning = 9 },
		"a fourth on one user": func(r *CLICapsResult) { r.PeakPerAccount = 4 },
		"a lost turn":          func(r *CLICapsResult) { r.Lost, r.Completed = 1, 77 },
		"a turn not counted":   func(r *CLICapsResult) { r.Refused = 1 },
		"a failure not coded":  func(r *CLICapsResult) { r.Completed, r.Failed = 77, 1 },
		"caps never reached":   func(r *CLICapsResult) { r.PeakRunning = 5 },
		"nothing completed":    func(r *CLICapsResult) { r.Completed, r.Lost = 0, 78 },
	} {
		r := good
		mutate(&r)
		if r.Err() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestCLICapsResultFailsOnFailedTurnsUnderItsOwnCode(t *testing.T) {
	r := CLICapsResult{Turns: 80, Accepted: 78, Refused: 2, Completed: 77, Failed: 1, FailedCodes: map[string]int{"database_busy": 1}, PeakRunning: 8, PeakPerAccount: 3, MaxRunning: 8, MaxPerAccount: 3}
	if err := r.Err(); err != nil {
		t.Fatalf("the caps verdict mixed in a failed turn: %v", err)
	}
	if err := r.TurnsErr(); err == nil || !strings.Contains(err.Error(), "turn_failed") || !strings.Contains(err.Error(), "database_busy 1") {
		t.Fatalf("err %v", err)
	}
	sends := CLICapsResult{Turns: 80, Accepted: 77, Refused: 2, SendFailed: 1, Completed: 77, PeakRunning: 8, PeakPerAccount: 3, MaxRunning: 8, MaxPerAccount: 3}
	if err := sends.Err(); err != nil {
		t.Fatalf("the caps verdict mixed in a failed send: %v", err)
	}
	if err := sends.TurnsErr(); err == nil || !strings.Contains(err.Error(), "send_failed") {
		t.Fatalf("err %v", err)
	}
}

type transcriptServer struct {
	send     int
	sendCode string
	messages string
	entries  string
}

func (ts transcriptServer) world(t *testing.T) (*World, capsTurn) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "POST":
			w.WriteHeader(ts.send)
			if ts.sendCode != "" {
				_, _ = w.Write([]byte(`{"error":"x","code":"` + ts.sendCode + `"}`))
			}
		case strings.HasSuffix(r.URL.Path, "/messages"):
			_, _ = w.Write([]byte(ts.messages))
		case strings.HasSuffix(r.URL.Path, "/entries"):
			_, _ = w.Write([]byte(ts.entries))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(srv.Close)
	client, err := NewClient(srv.URL, false)
	if err != nil {
		t.Fatal(err)
	}
	return &World{Workspace: 1}, capsTurn{user: &Actor{Client: client}, conv: 5, prompt: "loadturn-00-0"}
}

const (
	waitingMessages = `{"messages":[{"role":"user","text":"loadturn-00-0"},{"role":"assistant","text":"· waiting for another turn to finish"}]}`
	waitingEntries  = `{"entries":[{"kind":"pi.assistant","model":[{"role":"assistant"}]}]}`
	failedEntries   = `{"entries":[{"kind":"pi.tool","model":[{"role":"toolResult","toolName":"cli_turn","isError":true}]}]}`
	answeredMessage = `{"messages":[{"role":"assistant","text":"done: loadturn-00-0"}]}`
)

func drive(t *testing.T, ts transcriptServer, wait time.Duration) capsOutcome {
	t.Helper()
	w, turn := ts.world(t)
	start := make(chan struct{})
	close(start)
	return w.driveTurn(context.Background(), turn, start, wait)
}

func TestATurnThatOnlyShowsTheWaitingNoticeIsLostNotFailed(t *testing.T) {
	out := drive(t, transcriptServer{send: 202, messages: waitingMessages, entries: waitingEntries}, time.Second)
	if out.failed || out.answered || out.refused || out.sendFailed || out.turn.Code != "timeout" {
		t.Fatalf("outcome %+v", out)
	}
}

func TestATurnWhoseToolResultIsAnErrorIsFailedAtOnce(t *testing.T) {
	began := time.Now()
	out := drive(t, transcriptServer{send: 202, messages: waitingMessages, entries: failedEntries}, time.Minute)
	if !out.failed || out.answered || out.turn.Code != "turn_failed" || time.Since(began) > 10*time.Second {
		t.Fatalf("outcome %+v after %s", out, time.Since(began))
	}
}

func TestAFailedTurnKeepsItsClosedReasonAndNotItsText(t *testing.T) {
	entries := `{"entries":[{"kind":"pi.tool","model":[{"role":"toolResult","toolName":"cli_turn","isError":true,"content":[{"type":"text","text":"the CLI worker refused the turn: database is locked (5) (SQLITE_BUSY)"}]}]}]}`
	out := drive(t, transcriptServer{send: 202, messages: waitingMessages, entries: entries}, time.Minute)
	if !out.failed || out.reason != "database_busy" {
		t.Fatalf("outcome %+v", out)
	}
}

func TestEveryTurnFailureTextHasItsClosedCode(t *testing.T) {
	for text, code := range map[string]string{
		"the CLI worker refused the turn: database is locked (5) (SQLITE_BUSY)":                           "database_busy",
		"the CLI worker refused the turn: recording: database is locked":                                  "database_busy",
		"the CLI worker refused the turn: database is busy: the write waited its whole time for its turn": "database_busy",
		"the CLI worker refused the turn: SQLITE_BUSY":                                                    "database_busy",
		"the CLI worker refused the turn: the account was moved or disconnected":                          "worker_refused",
		"the server is unreachable right now: try again shortly":                                          "server_unreachable",
		"the CLI turn ended without an answer":                                                            "no_answer",
		"internal error":                                                                                  "internal",
		"the account has reached its usage limit":                                                         "usage_limit",
		"Claude Code needs you to sign in again":                                                          "login_required",
		"Claude Code wasn't signed in again within a day: sign in, then send your message again":          "login_required",
		"the CLI worker is not available in this conversation yet: it will be from the next message":      "tools_not_ready",
		"the Claude Code turn failed":                                                                     "cli_failed",
		"something nobody wrote down":                                                                     "other",
		"":                                                                                                "other",
	} {
		if got := turnFailureCode(text); got != code {
			t.Errorf("%q: %s, want %s", text, got, code)
		}
	}
	for _, f := range turnFailures {
		if got := turnFailureCode(f.text); got != f.code {
			t.Errorf("%q is shadowed by an earlier entry: %s, want %s", f.text, got, f.code)
		}
	}
}

func TestTheFailureTextIsReadFromTheToolResultsContent(t *testing.T) {
	for raw, want := range map[string]string{
		`[{"type":"text","text":"a"},{"type":"text","text":"b"}]`: "a\nb",
		`"plain"`: "plain",
		`null`:    "",
		`{"x":1}`: "",
	} {
		if got := contentText(json.RawMessage(raw)); got != want {
			t.Errorf("%s: %q, want %q", raw, got, want)
		}
	}
}

func TestATurnThatShowsItsPromptCompleted(t *testing.T) {
	out := drive(t, transcriptServer{send: 202, messages: answeredMessage, entries: waitingEntries}, time.Second)
	if !out.answered || out.failed || out.turn.Status != 200 {
		t.Fatalf("outcome %+v", out)
	}
}

func TestOnlyAClosed4xxCodeIsARefusal(t *testing.T) {
	for name, tc := range map[string]struct {
		ts      transcriptServer
		refused bool
		failed  bool
		code    string
	}{
		"a closed 4xx code":      {transcriptServer{send: 409, sendCode: "turn_in_progress"}, true, false, "turn_in_progress"},
		"a 4xx with no code":     {transcriptServer{send: 404}, false, true, "http_404"},
		"a server error":         {transcriptServer{send: 500, sendCode: "internal"}, false, true, "internal"},
		"a server error no code": {transcriptServer{send: 503}, false, true, "http_503"},
		"an unexpected success":  {transcriptServer{send: 200}, false, true, "unexpected_status"},
	} {
		out := drive(t, tc.ts, time.Second)
		if out.refused != tc.refused || out.sendFailed != tc.failed || out.send.Code != tc.code {
			t.Errorf("%s: outcome %+v", name, out)
		}
	}
}

func TestANetworkErrorOnSendIsAFailureNotARefusal(t *testing.T) {
	ts := transcriptServer{send: 202}
	w, turn := ts.world(t)
	client, err := NewClient("http://127.0.0.1:1", false)
	if err != nil {
		t.Fatal(err)
	}
	turn.user = &Actor{Client: client}
	start := make(chan struct{})
	close(start)
	out := w.driveTurn(context.Background(), turn, start, time.Second)
	if out.refused || !out.sendFailed || out.send.Code != "network" {
		t.Fatalf("outcome %+v", out)
	}
}

func TestCLICapsResultsHoldCountsOnly(t *testing.T) {
	caps := CLICapsResult{Users: 20, Turns: 80, RefusedCodes: map[string]int{CleanCode("bob@example.com refused"): 2}, FailedCodes: map[string]int{turnFailureCode("bob@example.com: database is locked"): 1, turnFailureCode("bob@example.com said no"): 1}}
	raw, err := json.Marshal(ScenarioResult{Name: ScenarioCLICaps, CLICaps: &caps})
	if err != nil {
		t.Fatal(err)
	}
	for _, free := range []string{"@", "bob", "example"} {
		if strings.Contains(string(raw), free) {
			t.Fatalf("%q reached the results: %s", free, raw)
		}
	}
}
