//go:build unix

package cliworker_test

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/nodes"
)

type fakeRelay struct {
	mu       sync.Mutex
	asked    []string
	released []string
	fail     error
	slow     time.Duration
}

const fakeRelayURL = "http://127.0.0.1:41999/mcp"

func (f *fakeRelay) Register(execution, serverToken string) (cliworker.Tools, func(), error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, execution+" "+serverToken)
	if f.fail != nil {
		return cliworker.Tools{}, nil, f.fail
	}
	return cliworker.Tools{URL: fakeRelayURL, Token: localTokenOf(execution)}, func() {
		time.Sleep(f.slow)
		f.mu.Lock()
		f.released = append(f.released, execution)
		f.mu.Unlock()
	}, nil
}

func localTokenOf(execution string) string {
	return "local" + hex.EncodeToString([]byte(execution)) + strings.Repeat("0", 16)
}

func (f *fakeRelay) registrations() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.asked...)
}

func (f *fakeRelay) releases() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.released...)
}

func (f *fakeRelay) waitReleased(t *testing.T, n int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if len(f.releases()) >= n {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("released %v, want %d", f.releases(), n)
}

func serverTurnToken() string {
	b := make([]byte, 24)
	for i := range b {
		b[i] = byte(i*7 + 3)
	}
	return "ttn1." + hex.EncodeToString(b)
}

func relayNode(t *testing.T, relay *fakeRelay) *nodeHarness {
	t.Helper()
	return newNode(t, func(m *cliworker.NodeMode, _ *cliworker.Config) {
		if relay != nil {
			m.Relay = relay
		}
	})
}

func tokenSpec(id string, user int64, cli cliworker.CLI, token string) cliworker.NodeTurnSpec {
	s := nspec(id, user, cli, "use the tools")
	s.ToolsToken = token
	return s
}

func filesHolding(t *testing.T, dir, needle string) []string {
	t.Helper()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	var found []string
	err = fs.WalkDir(root.FS(), ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if b, rerr := fs.ReadFile(root.FS(), path); rerr == nil && strings.Contains(string(b), needle) {
			found = append(found, filepath.Join(dir, path))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestTheCLIOfAComputersTurnHoldsTheRelaysTokenAndNeverTheServers(t *testing.T) {
	for _, cli := range []cliworker.CLI{cliworker.Claude, cliworker.Codex, cliworker.Grok} {
		t.Run(string(cli), func(t *testing.T) {
			relay := &fakeRelay{}
			h := relayNode(t, relay)
			dirs := h.dirs(t, 1, cli, clitest.Scenario{})
			server := serverTurnToken()
			events := h.run(t, tokenSpec("c7-1", 1, cli, server))
			if done := last(events); done.Status != cliworker.StatusOK {
				t.Fatalf("done = %+v", done)
			}
			local := localTokenOf("c7-1")
			calls := clitest.Calls(t, dirs.Config(cli))
			if len(calls) != 1 {
				t.Fatalf("calls = %d", len(calls))
			}
			if !contains(calls[0].Env, "TASKTO_TOOLS_TOKEN="+local) {
				t.Errorf("the CLI's environment has no relay token: %v", calls[0].Env)
			}
			for _, part := range append(append([]string{calls[0].Dir, calls[0].Prompt}, calls[0].Env...), calls[0].Args...) {
				if strings.Contains(part, server) {
					t.Errorf("the server's token is in %q", part)
				}
			}
			for _, e := range events {
				if strings.Contains(e.Text, server) {
					t.Errorf("the server's token is in an event: %+v", e)
				}
			}
			for _, root := range []string{h.state, h.work, dirs.Config(cli), dirs.Home} {
				if held := filesHolding(t, root, server); len(held) > 0 {
					t.Errorf("the server's token is in %v", held)
				}
			}
			if got := relay.registrations(); len(got) != 1 || got[0] != "c7-1 "+server {
				t.Errorf("the relay was asked %v", got)
			}
			if held := filesHolding(t, dirs.Config(cli), fakeRelayURL); len(held) == 0 {
				t.Errorf("the CLI's tools settings do not point at the relay")
			}
			relay.waitReleased(t, 1)
		})
	}
}

func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

func TestATurnWithoutAToolsTokenGetsNoRegistrationAndNoToolsSettings(t *testing.T) {
	relay := &fakeRelay{}
	h := relayNode(t, relay)
	dirs := h.dirs(t, 1, cliworker.Claude, clitest.Scenario{})
	h.run(t, nspec("c7-1", 1, cliworker.Claude, "plain"))
	if got := relay.registrations(); len(got) != 0 {
		t.Fatalf("the relay was asked %v", got)
	}
	for _, e := range clitest.Calls(t, dirs.Config(cliworker.Claude))[0].Env {
		if strings.HasPrefix(e, "TASKTO_TOOLS_TOKEN=") {
			t.Fatalf("a token in %q", e)
		}
	}
}

func TestAStartThatCarriesAToolsTokenOnAWorkerWithNoRelayIsRefusedAndRunsNothing(t *testing.T) {
	h := relayNode(t, nil)
	dirs := h.dirs(t, 1, cliworker.Claude, clitest.Scenario{})
	if attached, err := h.w.StartNode(tokenSpec("c7-1", 1, cliworker.Claude, serverTurnToken())); err == nil || attached {
		t.Fatalf("StartNode = %v, %v", attached, err)
	}
	if _, err := h.w.NodeTurnOf(nacct(1), "c7-1"); err == nil {
		t.Fatal("a turn exists")
	}
	if calls := clitest.Calls(t, dirs.Config(cliworker.Claude)); len(calls) != 0 {
		t.Fatalf("the CLI ran %d times", len(calls))
	}
}

func TestARegistrationThatFailsRefusesTheStart(t *testing.T) {
	relay := &fakeRelay{fail: errors.New("no listener")}
	h := relayNode(t, relay)
	dirs := h.dirs(t, 1, cliworker.Claude, clitest.Scenario{})
	if _, err := h.w.StartNode(tokenSpec("c7-1", 1, cliworker.Claude, serverTurnToken())); err == nil {
		t.Fatal("the start went on")
	}
	if calls := clitest.Calls(t, dirs.Config(cliworker.Claude)); len(calls) != 0 {
		t.Fatalf("the CLI ran %d times", len(calls))
	}
	if len(relay.releases()) != 0 {
		t.Fatalf("released %v", relay.releases())
	}
	for _, name := range []string{"identity", "paired"} {
		if _, err := os.Stat(filepath.Join(h.state, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("a start the relay refused left %s behind: %v", name, err)
		}
	}
}

func TestAnAccountIsBoundOnlyByAStartThatTheRelayAdmitted(t *testing.T) {
	relay := &fakeRelay{fail: errors.New("no listener")}
	h := relayNode(t, relay)
	h.dirs(t, 1, cliworker.Claude, clitest.Scenario{})
	h.dirs(t, 2, cliworker.Claude, clitest.Scenario{})
	if _, err := h.w.StartNode(tokenSpec("c7-1", 1, cliworker.Claude, serverTurnToken())); err == nil {
		t.Fatal("the start went on")
	}
	relay.mu.Lock()
	relay.fail = nil
	relay.mu.Unlock()
	if done := last(waitDone(t, h.start(t, tokenSpec("c7-2", 2, cliworker.Claude, serverTurnToken())), 30*time.Second)); done.Status != cliworker.StatusOK {
		t.Fatalf("another account's start after the relay came back: %+v", done)
	}
}

func TestABindThatFailsAfterTheRegistrationReleasesItAndTheRetryRegistersAgain(t *testing.T) {
	relay := &fakeRelay{}
	h := relayNode(t, relay)
	h.dirs(t, 1, cliworker.Claude, clitest.Scenario{})
	restore := cliworker.SetFaultForTest(func(op, path string) error {
		if op == "filesync" && filepath.Base(path) == "paired" {
			return errors.New("disk")
		}
		return nil
	})
	spec := tokenSpec("c7-1", 1, cliworker.Claude, serverTurnToken())
	if _, err := h.w.StartNode(spec); err == nil {
		t.Fatal("the start went on")
	}
	restore()
	if got := relay.releases(); len(got) != 1 {
		t.Fatalf("released %v after the failed bind", got)
	}
	if done := last(waitDone(t, h.start(t, spec), 30*time.Second)); done.Status != cliworker.StatusOK {
		t.Fatalf("the retry: %+v", done)
	}
	if got := relay.registrations(); len(got) != 2 {
		t.Fatalf("registrations %v", got)
	}
}

func TestAnAttachToARunningTurnRegistersNothingNew(t *testing.T) {
	relay := &fakeRelay{}
	h := relayNode(t, relay)
	h.dirs(t, 1, cliworker.Claude, clitest.Scenario{SleepMS: 600})
	spec := tokenSpec("c7-1", 1, cliworker.Claude, serverTurnToken())
	turn := h.start(t, spec)
	attached, err := h.w.StartNode(spec)
	if err != nil || !attached {
		t.Fatalf("the second start = %v, %v", attached, err)
	}
	if got := relay.registrations(); len(got) != 1 {
		t.Fatalf("the relay was asked %v", got)
	}
	if len(relay.releases()) != 0 {
		t.Fatalf("released %v while the turn runs", relay.releases())
	}
	waitDone(t, turn, 30*time.Second)
	relay.waitReleased(t, 1)
	time.Sleep(50 * time.Millisecond)
	if got := relay.releases(); len(got) != 1 {
		t.Fatalf("released %v", got)
	}
}

func TestAStartRefusedBeforeTheTurnExistsRegistersNothing(t *testing.T) {
	relay := &fakeRelay{}
	h := relayNode(t, relay)
	h.dirs(t, 1, cliworker.Claude, clitest.Scenario{SleepMS: 600})
	turn := h.start(t, nspec("c7-1", 1, cliworker.Claude, "first"))
	_, err := h.w.StartNode(tokenSpec("c7-2", 1, cliworker.Claude, serverTurnToken()))
	if !errors.Is(err, cliworker.ErrTurnClash) {
		t.Fatalf("the clashing start: %v", err)
	}
	if got := relay.registrations(); len(got) != 0 {
		t.Fatalf("the relay was asked %v", got)
	}
	waitDone(t, turn, 30*time.Second)
	if got := relay.releases(); len(got) != 0 {
		t.Fatalf("released %v", got)
	}
}

func TestAStoppedTurnReleasesItsRegistration(t *testing.T) {
	relay := &fakeRelay{}
	h := relayNode(t, relay)
	h.dirs(t, 1, cliworker.Claude, clitest.Scenario{SleepMS: 20000})
	h.start(t, tokenSpec("c7-1", 1, cliworker.Claude, serverTurnToken()))
	if _, err := h.w.StopNode(nacct(1), "c7-1"); err != nil {
		t.Fatal(err)
	}
	relay.waitReleased(t, 1)
}

func TestTheRegistrationIsRevokedBeforeTheTurnsEndIsVisible(t *testing.T) {
	relay := &fakeRelay{slow: 300 * time.Millisecond}
	h := relayNode(t, relay)
	h.dirs(t, 1, cliworker.Claude, clitest.Scenario{})
	h.run(t, tokenSpec("c7-1", 1, cliworker.Claude, serverTurnToken()))
	if got := relay.releases(); len(got) != 1 {
		t.Fatalf("released %v when the end became visible", got)
	}
}

func TestAStopRevokesTheRegistrationBeforeTheTurnHasEnded(t *testing.T) {
	relay := &fakeRelay{}
	h := relayNode(t, relay)
	h.dirs(t, 1, cliworker.Claude, clitest.Scenario{SleepMS: 60000})
	hold := make(chan struct{})
	var once sync.Once
	open := func() { once.Do(func() { close(hold) }) }
	defer cliworker.SetExitPauseForTest(func() { <-hold })()
	defer open()
	turn := h.start(t, tokenSpec("c7-1", 1, cliworker.Claude, serverTurnToken()))
	time.Sleep(300 * time.Millisecond)
	go func() { _, _ = h.w.StopNode(nacct(1), "c7-1") }()
	relay.waitReleased(t, 1)
	if _, ended, _ := turn.Events(0); ended {
		t.Fatal("the turn had already ended: the test proves nothing")
	}
	open()
	waitDone(t, turn, 30*time.Second)
}

func TestTheDeadlineRevokesTheRegistration(t *testing.T) {
	relay := &fakeRelay{}
	h := relayNode(t, relay)
	h.dirs(t, 1, cliworker.Claude, clitest.Scenario{SleepMS: 60000})
	spec := tokenSpec("c7-1", 1, cliworker.Claude, serverTurnToken())
	spec.TTLMillis = 700
	hold := make(chan struct{})
	var once sync.Once
	open := func() { once.Do(func() { close(hold) }) }
	defer cliworker.SetExitPauseForTest(func() { <-hold })()
	defer open()
	turn := h.start(t, spec)
	relay.waitReleased(t, 1)
	if _, ended, _ := turn.Events(0); ended {
		t.Fatal("the turn had already ended: the test proves nothing")
	}
	open()
	waitDone(t, turn, 30*time.Second)
}

func TestAMissingSessionRetryKeepsTheSameRegistration(t *testing.T) {
	relay := &fakeRelay{}
	h := relayNode(t, relay)
	dirs := h.dirs(t, 1, cliworker.Claude, clitest.Scenario{})
	spec := tokenSpec("c7-1", 1, cliworker.Claude, serverTurnToken())
	spec.Resume, spec.FallbackSession = true, "00000000-0000-4000-8000-0000000000ff"
	if done := last(waitDone(t, h.start(t, spec), 30*time.Second)); done.Status != cliworker.StatusOK {
		t.Fatalf("done = %+v", done)
	}
	calls := clitest.Calls(t, dirs.Config(cliworker.Claude))
	if len(calls) != 2 {
		t.Fatalf("calls = %d", len(calls))
	}
	for _, c := range calls {
		if !contains(c.Env, "TASKTO_TOOLS_TOKEN="+localTokenOf("c7-1")) {
			t.Errorf("a launch without the relay's token: %v", c.Env)
		}
	}
	if got := relay.registrations(); len(got) != 1 {
		t.Fatalf("registrations %v", got)
	}
	if got := relay.releases(); len(got) != 1 {
		t.Fatalf("releases %v", got)
	}
}

type httpPoster struct {
	url   string
	mu    sync.Mutex
	posts int
}

func (p *httpPoster) PostMCP(ctx context.Context, token, approval string, message []byte) (nodes.RelayReply, error) {
	p.mu.Lock()
	p.posts++
	p.mu.Unlock()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.url, bytes.NewReader(message))
	if err != nil {
		return nodes.RelayReply{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nodes.RelayReply{}, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(res.Body)
	return nodes.RelayReply{Status: res.StatusCode, Body: body}, err
}

func TestAFakeCLIsToolCallsReachTheServerThroughTheRealRelayWithTheServersTokenOnly(t *testing.T) {
	for _, cli := range cliworker.CLIs {
		t.Run(string(cli), func(t *testing.T) {
			stub := newToolsStub(t)
			relay, err := nodes.NewToolRelay()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = relay.Close() })
			poster := &httpPoster{url: stub.url}
			relay.Use(poster)
			h := newNode(t, func(m *cliworker.NodeMode, _ *cliworker.Config) { m.Relay = relay })
			h.dirs(t, 1, cli, clitest.Scenario{MCP: []clitest.MCPCall{{Tool: "list_spaces"}, {Tool: "write_doc"}}})
			server := serverTurnToken()
			done := last(waitDone(t, h.start(t, tokenSpec("c7-1", 1, cli, server)), 30*time.Second))
			if done.Status != cliworker.StatusOK {
				t.Fatalf("done = %+v", done)
			}
			for _, tool := range []string{"list_spaces", "write_doc"} {
				if got, want := mcpOutcome(done.Text, tool), "ok "+tool+" for Bearer "+server; got != want {
					t.Errorf("%s: %q, want %q", tool, got, want)
				}
			}
			for _, call := range stub.called() {
				if !strings.HasSuffix(call, " Bearer "+server) {
					t.Errorf("the server saw %q", call)
				}
			}
			if poster.posts < 2 {
				t.Errorf("posts = %d", poster.posts)
			}
		})
	}
}
