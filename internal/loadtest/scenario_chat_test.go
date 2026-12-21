package loadtest

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/privcheck"
)

func chatConfig() Config {
	return Config{
		AgentEntry: "agent/dist/index.js",
		Chat:       ChatConfig{Enabled: true, Levels: []int{1, 5}, Events: 30, Delay: 100 * time.Millisecond, Viewers: 2, Readers: 4, Restarts: []string{"term", "kill"}},
	}
}

func TestChatConfigRefusesWhatItCannotRun(t *testing.T) {
	if err := chatConfig().Validate(); err != nil {
		t.Fatalf("a valid chat config: %v", err)
	}
	cases := map[string]func(*Config){
		"no agent runtime":                 func(c *Config) { c.AgentEntry = "" },
		"with -url":                        func(c *Config) { c.URL = "http://127.0.0.1:1" },
		"no levels":                        func(c *Config) { c.Chat.Levels = nil },
		"too many convs":                   func(c *Config) { c.Chat.Levels = []int{201} },
		"no events":                        func(c *Config) { c.Chat.Events = 0 },
		"a long pause":                     func(c *Config) { c.Chat.Delay = time.Minute },
		"fewer readers":                    func(c *Config) { c.Chat.Readers = 1 },
		"another signal":                   func(c *Config) { c.Chat.Restarts = []string{"hup"} },
		"entry without -chat":              func(c *Config) { c.Chat = ChatConfig{} },
		"too many viewers":                 func(c *Config) { c.Chat.Viewers, c.Chat.Readers = 33, 40 },
		"too many readers":                 func(c *Config) { c.Chat.Readers = 65 },
		"negative viewer pool":             func(c *Config) { c.Chat.Viewers = -1 },
		"a turn too short for the streams": func(c *Config) { c.Chat.Delay = time.Millisecond },
	}
	for name, mutate := range cases {
		cfg := chatConfig()
		mutate(&cfg)
		if err := cfg.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestNodeMajor(t *testing.T) {
	for in, want := range map[string]int{"v22.19.0\n": 22, "v26.15.1": 26, "v8.0.0": 8, "": 0, "node": 0} {
		if got := nodeMajor(in); got != want {
			t.Errorf("nodeMajor(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestChatNamesTheMissingAgentRuntime(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is not installed")
	}
	cfg := chatConfig()
	cfg.AgentEntry = filepath.Join(t.TempDir(), "index.js")
	err := cfg.chatPrerequisites()
	if err == nil || !strings.Contains(err.Error(), "agent runtime") {
		t.Fatalf("a missing runtime: %v", err)
	}
	if err := os.WriteFile(cfg.AgentEntry, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := cfg.chatPrerequisites(); err != nil {
		t.Fatalf("a present runtime: %v", err)
	}
}

func TestChatStartsTheServerWithTheAgentOnly(t *testing.T) {
	cfg := chatConfig()
	flags := cfg.withChatFlags([]string{"-x"})
	if got := strings.Join(flags, " "); got != "-x -agent -agent-entry=agent/dist/index.js" {
		t.Fatalf("flags %q", got)
	}
	cfg.Chat.Enabled = false
	if flags := cfg.withChatFlags([]string{"-x"}); len(flags) != 1 {
		t.Fatalf("flags without -chat: %v", flags)
	}
	cfg.Chat.Enabled = true
	if names, err := ServerFlagNames(cfg.withChatFlags(nil)); err != nil || strings.Join(names, " ") != "-agent -agent-entry" {
		t.Fatalf("names %v, err %v", names, err)
	}
}

func TestChatResultFailsOnEachBrokenGuarantee(t *testing.T) {
	good := func() *ChatResult {
		return &ChatResult{
			Streams:  &StreamsResult{CapOpened: streamCap, CapCode: "too_many_streams", CapReopened: true, LostDuringTurn: true, LostStreamEnded: true, LostDenied: true},
			Restarts: []RestartResult{{Signal: "term", Conversations: 25, Replied: 25, Recovered: true, InFlight: 12}},
		}
	}
	if err := good().Err(); err != nil {
		t.Fatalf("a good result: %v", err)
	}
	if err := (*ChatResult)(nil).Err(); err != nil {
		t.Fatalf("no chat: %v", err)
	}
	cases := map[string]struct {
		mutate func(*ChatResult)
		want   error
	}{
		"setup":           {func(r *ChatResult) { r.SetupFailure = "provider" }, ErrChatSetup},
		"cap not held":    {func(r *ChatResult) { r.Streams.CapOpened = streamCap + 1 }, ErrStreamCap},
		"cap code":        {func(r *ChatResult) { r.Streams.CapCode = "other" }, ErrStreamCap},
		"cap not freed":   {func(r *ChatResult) { r.Streams.CapReopened = false }, ErrStreamCap},
		"leak":            {func(r *ChatResult) { r.Streams.LeakedEvents = 1 }, ErrStreamLeak},
		"lost not denied": {func(r *ChatResult) { r.Streams.LostDenied = false }, ErrStreamLeak},
		"stream kept":     {func(r *ChatResult) { r.Streams.LostStreamEnded = false }, ErrStreamLeak},
		"vacuous loss":    {func(r *ChatResult) { r.Streams.LostDuringTurn = false }, ErrAccessLoss},
		"repeated turn":   {func(r *ChatResult) { r.Restarts[0].RepeatedTurns = 1 }, ErrTurnRepeated},
		"retry made turn": {func(r *ChatResult) { r.Restarts[0].RetryNewSubmission = 1 }, ErrTurnRepeated},
		"unsettled":       {func(r *ChatResult) { r.Restarts[0].Unsettled = 1; r.Restarts[0].Replied = 24 }, ErrNotSettled},
		"unanswered":      {func(r *ChatResult) { r.Restarts[0].Unanswered = 1; r.Restarts[0].Replied = 24 }, ErrNotSettled},
		"lost one":        {func(r *ChatResult) { r.Restarts[0].Replied = 24 }, ErrNotSettled},
		"never came back": {func(r *ChatResult) { r.Restarts[0].Recovered = false }, ErrNotRestarted},
		"nothing running": {func(r *ChatResult) { r.Restarts[0].InFlight = 0 }, ErrNotInterrupted},
		"wait expired":    {func(r *ChatResult) { r.Restarts[0].WaitExpired = true }, ErrNotInterrupted},
	}
	for name, c := range cases {
		r := good()
		c.mutate(r)
		if err := r.Err(); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", name, err, c.want)
		}
	}
}

func TestWatcherCountsEventsAfterTheAccessWasLost(t *testing.T) {
	wt := newWatcher()
	wt.armed.Store(true)
	lost := time.Now()
	wt.on(StreamEvent{Type: "ops", At: lost.Add(-time.Second), Data: userEcho})
	select {
	case <-wt.first:
		t.Fatal("the echo of the user's message was taken for the first event")
	default:
	}
	wt.on(StreamEvent{Type: "ops", At: lost.Add(-time.Second), Data: assistantOp})
	select {
	case <-wt.first:
	default:
		t.Fatal("the first event was not noted")
	}
	wt.lostAt.Store(lost.UnixNano())
	wt.on(StreamEvent{Type: "ops", At: lost.Add(accessLossGrace / 2)})
	wt.on(StreamEvent{Type: "end", At: lost.Add(time.Hour)})
	if wt.leaked.Load() != 0 {
		t.Fatalf("events inside the grace or the end event counted: %d", wt.leaked.Load())
	}
	wt.on(StreamEvent{Type: "ops", At: lost.Add(2 * accessLossGrace)})
	wt.on(StreamEvent{Type: "value", At: lost.Add(2 * accessLossGrace)})
	if wt.leaked.Load() != 2 {
		t.Fatalf("leaked %d, want 2", wt.leaked.Load())
	}
}

func TestWatchReadsEventsAndRefusals(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/open", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "retry: 1\n\ndata: {\"type\":\"value\"}\n\n: heartbeat\n\ndata: {\"type\":\"ops\"}\n\ndata: not json\n\ndata: {\"type\":\"end\"}\n\n")
	})
	mux.HandleFunc("/full", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = fmt.Fprint(w, `{"error":"x","code":"too_many_streams"}`)
	})
	mux.HandleFunc("/gone", func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) })
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c, err := NewClient(srv.URL, false)
	if err != nil {
		t.Fatal(err)
	}
	var seen []string
	stream, reply := c.Watch(context.Background(), "/open", func(ev StreamEvent) { seen = append(seen, ev.Type) })
	if stream == nil || !reply.OK() {
		t.Fatalf("open: %+v", reply)
	}
	select {
	case <-stream.Ended():
	case <-time.After(5 * time.Second):
		t.Fatal("the stream did not end with the body")
	}
	stream.Close()
	if strings.Join(seen, ",") != "value,ops,end" {
		t.Fatalf("events %v", seen)
	}
	if stream, reply := c.Watch(context.Background(), "/full", nil); stream != nil || reply.Status != 429 || reply.Code != "too_many_streams" {
		t.Fatalf("full: %+v", reply)
	}
	if stream, reply := c.Watch(context.Background(), "/gone", nil); stream != nil || reply.Status != 404 || reply.Code != "http_404" {
		t.Fatalf("gone: %+v", reply)
	}
}

func postTurn(t *testing.T, url, body string) string {
	t.Helper()
	resp, err := http.Post(url+"/chat/completions", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var data strings.Builder
	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		data.WriteString(scanner.Text() + "\n")
	}
	return data.String()
}

func TestFakeModelStreamsTheScriptAndCountsTurnsByMarker(t *testing.T) {
	model, err := StartFakeModel(3, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	out := postTurn(t, model.URL, `{"messages":[{"role":"user","content":"old load-turn-aaa-l1-0"},{"role":"assistant","content":"ok"},{"role":"user","content":[{"type":"text","text":"Answer load-turn-aaa-l1-7 briefly."}]}],"stream":true}`)
	if got := strings.Count(out, `"content":"word "`); got != 3 || !strings.Contains(out, "data: [DONE]") {
		t.Fatalf("%d events in %q", got, out)
	}
	postTurn(t, model.URL, `{"messages":[{"role":"user","content":"load-turn-aaa-l1-7"}]}`)
	postTurn(t, model.URL, `{"messages":[{"role":"user","content":"a title, no marker"}]}`)
	started, completed := model.Turns()
	if started["load-turn-aaa-l1-7"] != 2 || completed["load-turn-aaa-l1-7"] != 2 || started["load-turn-aaa-l1-0"] != 0 || len(started) != 1 {
		t.Fatalf("started %v completed %v", started, completed)
	}
}

func TestFakeModelDoesNotCompleteATurnTheClientLeft(t *testing.T) {
	model, err := StartFakeModel(50, 20*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	defer model.Close()
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, model.URL+"/chat/completions", strings.NewReader(`{"messages":[{"role":"user","content":"load-turn-bbb-l1-0"}]}`))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := resp.Body.Read(make([]byte, 1)); err != nil {
		t.Fatal(err)
	}
	cancel()
	_ = resp.Body.Close()
	time.Sleep(200 * time.Millisecond)
	started, completed := model.Turns()
	if started["load-turn-bbb-l1-0"] != 1 || completed["load-turn-bbb-l1-0"] != 0 {
		t.Fatalf("started %v completed %v", started, completed)
	}
}

func TestServerRestartKeepsTheDataDirectoryAndTheAddress(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake server is a shell script")
	}
	dir := t.TempDir()
	script := filepath.Join(dir, "fake-server")
	body := "#!/bin/sh\nwhile [ $# -gt 0 ]; do case $1 in -addr) addr=$2; shift;; -data-dir) data=$2; shift;; esac; shift; done\n" +
		"mkdir -p \"$data\"; echo $$ >> \"$data/pids\"\necho \"taskto listening addr=$addr version=fake\" >&2\nexec sleep 60\n"
	if err := os.WriteFile(script, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	server, err := StartServer(context.Background(), StartOptions{Bin: script, Flags: []string{"-flag"}})
	if err != nil {
		t.Fatal(err)
	}
	defer server.Stop()
	base, first := server.Base, server.pid()
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
				_, _ = server.Base, server.Version
			}
		}
	}()
	defer func() { close(stop); <-done }()
	for _, kill := range []bool{false, true} {
		if err := server.Restart(context.Background(), kill); err != nil {
			t.Fatal(err)
		}
		if server.Base != base || server.pid() == first {
			t.Fatalf("base %s, pid %d after restart (kill %v)", server.Base, server.pid(), kill)
		}
		first = server.pid()
	}
	raw, err := os.ReadFile(filepath.Join(server.DataDir(), "pids"))
	if err != nil {
		t.Fatal(err)
	}
	if lines := strings.Fields(string(raw)); len(lines) != 3 || lines[0] == lines[1] || lines[1] == lines[2] {
		t.Fatalf("the server ran as %v, want three processes on one data directory", lines)
	}
}

func TestProbeIgnoresAttemptsWhileTheServerRestarts(t *testing.T) {
	probe := &Probe{}
	probe.Pause()
	probe.attempt(context.Background(), Reply{Code: "network"})
	probe.Resume()
	if got := probe.Result(); got.Attempts != 0 || got.Unexpected != 0 {
		t.Fatalf("paused attempts counted: %+v", got)
	}
	probe.attempt(context.Background(), Reply{Status: 404})
	if got := probe.Result(); got.Attempts != 1 || got.Denied != 1 {
		t.Fatalf("resumed attempts: %+v", got)
	}
}

func TestChatStreamsAndRestartsAgainstTheRealServer(t *testing.T) {
	if os.Getenv("TASKTO_AGENT_IT") != "1" {
		t.Skip("set TASKTO_AGENT_IT=1 to run the agent sidecar integration tests")
	}
	entry, err := filepath.Abs("../../agent/dist/index.js")
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(t.TempDir(), "taskto")
	if out, err := exec.Command("go", "build", "-o", bin, "../../cmd/taskto").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	var flags []string
	if len(privcheck.Process{}.Problems(context.Background())) > 0 {
		flags = []string{"-" + privcheck.OverrideFlag}
	}
	profile, _ := LookupProfile("smoke")
	profile.DocsPerSpace = 2
	results, err := Run(context.Background(), Config{
		Profile: profile, Seed: 5, Bin: bin, ServerFlags: flags, Clients: []int{1}, Duration: 200 * time.Millisecond,
		ReadyTimeout: time.Minute, Out: filepath.Join(t.TempDir(), "results.json"), AgentEntry: entry,
		Chat: ChatConfig{Enabled: true, Levels: []int{1, 3}, Events: 60, Delay: 50 * time.Millisecond, Viewers: 1, Readers: 2, Restarts: []string{"term", "kill"}},
	}, os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	chat := results.Scenarios[1].Chat
	if len(chat.Levels) != 2 || chat.Streams == nil || len(chat.Restarts) != 2 {
		t.Fatalf("chat: %+v", chat)
	}
	for _, level := range chat.Levels {
		if level.Ops["completion"].Count != level.Clients || level.Ops["completion"].Errors != 0 || level.Ops["first_event"].Errors != 0 {
			t.Errorf("level %d: %+v", level.Clients, level.Ops)
		}
	}
	for _, restart := range chat.Restarts {
		if !restart.Recovered || restart.InFlight == 0 || restart.WaitExpired || restart.Unsettled != 0 || restart.RepeatedTurns != 0 || restart.TurnsCompleted < restart.Conversations {
			t.Errorf("%s restart: %+v", restart.Signal, restart)
		}
	}
	if results.Isolation.Attempts == 0 || results.Isolation.Violations != 0 || results.Isolation.Unexpected != 0 {
		t.Fatalf("isolation: %+v", results.Isolation)
	}
}

func TestChatRampAgainstTheRealServer(t *testing.T) {
	if os.Getenv("TASKTO_AGENT_IT") != "1" {
		t.Skip("set TASKTO_AGENT_IT=1 to run the agent sidecar integration tests")
	}
	entry, err := filepath.Abs("../../agent/dist/index.js")
	if err != nil {
		t.Fatal(err)
	}
	bin := filepath.Join(t.TempDir(), "taskto")
	if out, err := exec.Command("go", "build", "-o", bin, "../../cmd/taskto").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	var flags []string
	if len(privcheck.Process{}.Problems(context.Background())) > 0 {
		flags = []string{"-" + privcheck.OverrideFlag}
	}
	profile, _ := LookupProfile("smoke")
	profile.DocsPerSpace = 2
	results, err := Run(context.Background(), Config{
		Profile: profile, Seed: 5, Bin: bin, ServerFlags: flags, Clients: []int{1}, Duration: 200 * time.Millisecond,
		ReadyTimeout: time.Minute, Out: filepath.Join(t.TempDir(), "results.json"), AgentEntry: entry,
		Chat: ChatConfig{Enabled: true, Levels: []int{1, 3}, Events: 10, Delay: 20 * time.Millisecond},
	}, os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	chat := results.Scenarios[1].Chat
	if len(chat.Levels) != 2 {
		t.Fatalf("chat: %+v", chat)
	}
	for _, level := range chat.Levels {
		if level.Ops["completion"].Count != level.Clients || level.Ops["completion"].Errors != 0 || level.Ops["first_event"].Errors != 0 {
			t.Errorf("level %d: %+v", level.Clients, level.Ops)
		}
		if first := level.Ops["first_event"]; first.P50US < (20 * time.Millisecond).Microseconds() {
			t.Errorf("level %d: the first event came in %d us, before the model's own delay", level.Clients, first.P50US)
		}
		if level.SidecarRSSPeakKiB == 0 {
			t.Errorf("level %d: no sidecar memory", level.Clients)
		}
	}
	if !results.Server.AgentRuntime {
		t.Error("the results don't say the server ran with the agent runtime")
	}
	if results.Isolation.Attempts == 0 || results.Isolation.Violations != 0 || results.Isolation.Unexpected != 0 {
		t.Fatalf("isolation: %+v", results.Isolation)
	}
}

const (
	userEcho    = `{"type":"ops","ops":[["p",["entries"],0,0,[{"kind":"taskto.input","model":[{"role":"user","content":"Answer load-turn-a-l1-0 briefly."}]}]]]}`
	assistantOp = `{"type":"ops","ops":[["s",["docs","pi.live","generation","message"],{"role":"assistant","content":[{"type":"text","text":"word "}]}]]}`
)

func TestAssistantOutputIsTheModelsFirstOpAndNotTheUsersEcho(t *testing.T) {
	attempt := `{"type":"ops","ops":[["s",["docs","pi.live","generation"],{"attempt":1}]]}`
	if assistantOutput(userEcho) || assistantOutput(attempt) || !assistantOutput(assistantOp) {
		t.Fatal("the first event is not the assistant's first op")
	}
}

func TestKillGivesUpOnAProcessThatDoesNotExit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the process is sleep")
	}
	cmd := exec.Command("sleep", "30")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Wait() }()
	old := killWait
	killWait = 50 * time.Millisecond
	defer func() { killWait = old }()
	server := &Server{cmd: cmd, exited: make(chan struct{})}
	began := time.Now()
	server.Kill()
	if time.Since(began) > 5*time.Second {
		t.Fatal("Kill waited for a process that never reported exiting")
	}
}

func TestViewerWithNoEventRecordsHowLongItWaited(t *testing.T) {
	wt := newWatcher()
	op := viewerFirstEvent(wt, time.Now().Add(-3*time.Second))
	if op.Code != "timeout" || op.Elapsed < 3*time.Second {
		t.Fatalf("a viewer that saw nothing: %+v", op)
	}
	wt.armed.Store(true)
	at := time.Now()
	wt.on(StreamEvent{Type: "ops", At: at, Data: assistantOp})
	if op := viewerFirstEvent(wt, at.Add(-time.Second)); op.Code != "" || op.Elapsed != time.Second {
		t.Fatalf("a viewer that saw the model's first op: %+v", op)
	}
}

func TestAwaitingTheFirstEventEndsWhenTheTurnsAreOver(t *testing.T) {
	never := make(chan time.Time)
	done := make(chan struct{})
	close(done)
	finished := make(chan bool)
	go func() { finished <- awaitFirst(context.Background(), never, done) }()
	select {
	case got := <-finished:
		if got {
			t.Fatal("an event that never came was reported")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the wait for the first event outlived the turns")
	}
	arrived := make(chan time.Time, 1)
	arrived <- time.Now()
	if !awaitFirst(context.Background(), arrived, make(chan struct{})) {
		t.Fatal("the first event was not reported")
	}
}
