package nodes

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/nodejobs"
	"taskto.ai/taskto/internal/privcheck"
	"taskto.ai/taskto/internal/winsec"
	"taskto.ai/taskto/internal/wintest"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "keeper-run" {
		os.Exit(keeperChild())
	}
	if len(os.Args) == 2 && os.Args[1] == keeperArgument && os.Getenv("TASKTO_TEST_KEEP_RECORD") != "" {
		os.Exit(recordKeeperStart())
	}
	if len(os.Args) > 1 && os.Args[1] == "keeper-stub" {
		os.Exit(keeperStub())
	}
	if len(os.Args) > 1 && os.Args[1] == "keeper-stub-refuse" {
		os.Exit(ExitPermanent)
	}
	if len(os.Args) > 1 && os.Args[1] == "keeper-stub-crash" {
		os.Exit(keeperCrash(1))
	}
	if len(os.Args) > 1 && os.Args[1] == cliworker.ApproveArg {
		os.Exit(cliworker.RunApprove(os.Args[2:]))
	}
	if len(os.Args) == 3 && os.Args[1] == nodejobs.SuperviseArg {
		os.Exit(nodejobs.Supervise(os.Args[2], func() func() { return func() {} }))
	}
	switch filepath.Base(os.Args[0]) {
	case "codex.exe":
		os.Exit(syntheticCodex())
	case "grok.exe":
		os.Exit(syntheticGrok())
	}
	if filepath.Base(os.Args[0]) == "synthetic.exe" && slices.Contains(os.Args, "--permission-prompt-tool") {
		os.Exit(syntheticTurn())
	}
	if filepath.Base(os.Args[0]) == "synthetic.exe" && len(os.Args) > 2 && os.Args[1] == "auth" {
		os.Exit(syntheticAuth())
	}
	os.Exit(m.Run())
}

func syntheticRequest(token string) bool {
	i := slices.Index(os.Args, "--mcp-config")
	var config struct {
		MCPServers map[string]struct {
			URL     string
			Headers map[string]string
		}
	}
	if i < 0 || i+1 >= len(os.Args) || json.Unmarshal([]byte(os.Args[i+1]), &config) != nil {
		return false
	}
	server := config.MCPServers["taskto"]
	if server.Headers["Authorization"] != "Bearer ${TASKTO_TOOLS_TOKEN}" {
		return false
	}
	ctx, end := context.WithTimeout(context.Background(), 5*time.Second)
	defer end()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, server.URL, strings.NewReader(relayMessage))
	if err != nil || req.URL.Scheme != "http" || req.URL.Hostname() != "127.0.0.1" || req.URL.Path != "/mcp" {
		return false
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 256))
	return err == nil && res.StatusCode == http.StatusOK && string(b) == `{"ok":true}`
}

func syntheticTurn() int {
	config := os.Getenv("CLAUDE_CONFIG_DIR")
	token := os.Getenv("TASKTO_TOOLS_TOKEN")
	if config == "" || len(token) != 64 || token == strings.Repeat("b", 64) || strings.Contains(strings.Join(os.Args, " "), token) || slices.Contains(os.Args, "bypassPermissions") || privcheck.Ordinary(windows.GetCurrentProcessToken()) != nil {
		return 1
	}
	in := bufio.NewReader(os.Stdin)
	line, err := in.ReadString('\n')
	if err != nil || !strings.Contains(line, "synthetic prompt") {
		return 2
	}
	fmt.Println(`{"type":"control_request","request_id":"choice","request":{"subtype":"can_use_tool","tool_name":"Write","input":{"path":"files/space/private.txt"}}}`)
	var control struct {
		Response struct {
			ID       string `json:"request_id"`
			Response struct {
				Behavior string `json:"behavior"`
			}
		}
	}
	if json.NewDecoder(in).Decode(&control) != nil || control.Response.ID != "choice" {
		return 3
	}
	result := control.Response.Response.Behavior
	if result != "allow" && result != "deny" {
		return 4
	}
	if result == "allow" {
		if !syntheticRequest(token) {
			return 5
		}
		dir, err := os.Getwd()
		if err != nil || filepath.Base(dir) != "c17" || filepath.Dir(dir) != filepath.Dir(filepath.Dir(config)) {
			return 6
		}
		owner, err := winsec.UserSID(windows.GetCurrentProcessToken())
		if err != nil {
			return 7
		}
		policy := winsec.Private{Owner: owner}
		folder := filepath.Join(dir, "files", "space")
		f, err := policy.Open(folder, "private.txt")
		if err != nil {
			return 8
		}
		b, err := io.ReadAll(io.LimitReader(f, 5))
		if f.Close() != nil || err != nil || string(b) != "text" || policy.Replace(folder, "private.txt", []byte("edit")) != nil {
			return 9
		}
	}
	fmt.Printf(`{"type":"result","session_id":"session","subtype":"success","result":"%s"}`+"\n", result)
	return 0
}

func runFilteredNode(t *testing.T) bool {
	t.Helper()
	if privcheck.Ordinary(windows.GetCurrentProcessToken()) == nil {
		return true
	}
	if os.Getenv("TASKTO_TEST_ORDINARY") != "" {
		t.Fatal("test process is not ordinary")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "-test.run=^"+t.Name()+"$", "-test.v")
	cmd.SysProcAttr = &syscall.SysProcAttr{Token: syscall.Token(wintest.Filtered(t))}
	cmd.Env = append(os.Environ(), "TASKTO_TEST_ORDINARY=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v", out, err)
	}
	return false
}

func startSession(t *testing.T, s *windowsSession) (*gateHarness, func() error) {
	t.Helper()
	gate, node := net.Pipe()
	done := make(chan error, 1)
	ctx, cancel := context.WithCancel(t.Context())
	go func() { done <- s.serve(ctx, node, "unknown") }()
	if _, err := gate.Write(encodePinFrame(testAccount, testMark)); err != nil {
		t.Fatal(err)
	}
	end := func() error {
		cancel()
		_ = gate.Close()
		select {
		case err := <-done:
			return err
		case <-time.After(10 * time.Second):
			return errors.New("session stayed open")
		}
	}
	return newGateHarness(t, gate), end
}

func sessionHarness(t *testing.T, s *windowsSession) *gateHarness {
	t.Helper()
	h, end := startSession(t, s)
	t.Cleanup(func() {
		if err := end(); !errors.Is(err, errNodeLinkClosed) {
			t.Error("unexpected session end", err)
		}
	})
	return h
}

func sessionClient(t *testing.T, h *gateHarness, id uint32) (*cliworker.Remote, net.Conn) {
	t.Helper()
	conn := h.tunnel(id)
	return cliworker.NewRemoteWith(&http.Client{Transport: h2Client(t, conn)}), conn
}

func logContains(s *windowsSession, action string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := os.ReadFile(filepath.Join(s.dir, "session.log"))
	return err == nil && strings.Contains(string(b), " "+action+"\n")
}

func syntheticSession(t *testing.T) *windowsSession {
	t.Helper()
	s := testWindowsSession(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(s.dir)
	if err := s.policy.WriteNew(dir, "synthetic.exe", body); err != nil {
		t.Fatal(err)
	}
	s.operations = &cliworker.WindowsNode{Program: filepath.Join(dir, "synthetic.exe")}
	return s
}

func TestWindowsGateApprovedTurns(t *testing.T) {
	if !runFilteredNode(t) {
		return
	}
	s := syntheticSession(t)
	h := sessionHarness(t, s)
	gate := serveRelayGate(t, &nodeRig{t: t, harness: h}, func(relayCall) (int, []byte) { return http.StatusOK, []byte(`{"ok":true}`) })
	client, conn := sessionClient(t, h, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Second)
	defer cancel()
	a := testAccount
	spec := cliworker.NodeTurnSpec{ID: "first", User: a.User, Identity: a.Identity, CLI: cliworker.Claude, Conversation: 17, Session: "session", Prompt: "synthetic prompt", Permissions: cliworker.AllowAll, ToolsToken: strings.Repeat("b", 64), TTLMillis: 40000}
	other := spec
	other.User++
	if _, err := client.StartNodeTurn(ctx, other); err == nil {
		t.Fatal("foreign user")
	}
	other = spec
	other.Identity = strings.Repeat("1", 32)
	if _, err := client.StartNodeTurn(ctx, other); err == nil {
		t.Fatal("foreign pin")
	}
	other = spec
	other.ID = "stopped"
	if over, err := client.StopNodeTurn(ctx, a, other.ID); err != nil || !over {
		t.Fatal(over, err)
	}
	if _, err := client.StartNodeTurn(ctx, other); !errors.Is(err, cliworker.ErrStopped) {
		t.Fatal("delayed start", err)
	}
	question := func() string {
		var id string
		awaitGate(t, "approval", func() bool {
			qs, err := client.NodePermissions(ctx, a, spec.Conversation)
			if err != nil {
				t.Fatal(err)
			}
			if len(qs) != 1 {
				return false
			}
			id = qs[0].ID
			return qs[0].Turn == spec.ID
		})
		return id
	}
	for _, want := range []string{"allow", "deny", "stop", "revoke"} {
		lim := cliworker.DefaultFileLimits()
		const file = "space/private.txt"
		seed, err := client.FilesPut(ctx, a, spec.Conversation, lim, nil, testWindowsArchive(t, file))
		if err != nil || len(seed.Written) != 1 {
			t.Fatal("seed", err)
		}
		spec.ID = want
		if attached, err := client.StartNodeTurn(ctx, spec); err != nil || attached {
			t.Fatal("start", attached, err)
		}
		id := question()
		if _, err := client.FilesRemove(ctx, a, spec.Conversation); !errors.Is(err, cliworker.ErrBusy) {
			t.Fatal("live turn lost its files", err)
		}
		switch want {
		case "allow":
			_ = conn.Close()
			awaitGate(t, "offline", func() bool { return logContains(s, "offline") })
			client, _ = sessionClient(t, h, 2)
			if attached, err := client.StartNodeTurn(ctx, spec); err != nil || !attached || question() != id {
				t.Fatal("reconnect", err)
			}
		case "stop":
			if over, err := client.StopNodeTurn(ctx, a, spec.ID); err != nil || !over {
				t.Fatal(over, err)
			}
			if err := client.NodeAnswer(ctx, a, spec.Conversation, id, true); err == nil {
				t.Fatal("late answer")
			}
			continue
		case "revoke":
			h.send(frameStop, stopRevoked, nil)
			awaitGate(t, "revoked", func() bool {
				return logContains(s, "revoked") && strings.Count(windowsLog(t, s, "session.log"), " turn-stopped\n") == 2
			})
			continue
		}
		if err := client.NodeAnswer(ctx, a, spec.Conversation, id, want == "allow"); err != nil {
			t.Fatal(err)
		}
		guard := cliworker.NewNodeEventGuard(spec.CLI, spec.Session, "", nil)
		for after := 0; ; {
			events, done, next, err := client.NodeEventsUpTo(ctx, a, spec.ID, after, guard)
			if err != nil {
				t.Fatal(err)
			}
			if done {
				if last := events[len(events)-1]; last.Status != cliworker.StatusOK || last.Text != want {
					t.Fatal(last)
				}
				break
			}
			after = next
		}
		var data bytes.Buffer
		if err := client.FilesCollect(ctx, a, spec.Conversation, lim, seed.Written, &data); err != nil {
			t.Fatal("collect", err)
		}
		var got []string
		report, err := cliworker.ReadCollected(&data, lim, func(f cliworker.CollectedFile, r io.Reader) error {
			b, err := io.ReadAll(r)
			got = append(got, f.Path+"="+string(b))
			return err
		})
		var edits []string
		if want == "allow" {
			edits = []string{file + "=edit"}
		}
		if err != nil || len(report.Gone) != 0 || !slices.Equal(got, edits) {
			t.Fatal(want, got, report, err)
		}
	}
	calls := gate.seen()
	if len(calls) != 1 || calls[0].token != spec.ToolsToken || string(calls[0].message) != relayMessage {
		t.Fatal("wrong relay calls")
	}
	log := windowsLog(t, s, "session.log")
	if strings.Count(log, " tool-request\n") != 1 || strings.Count(log, " ask-edit\n") != 4 {
		t.Fatal(log)
	}
	for _, value := range []string{spec.ToolsToken, spec.Prompt, "private.txt", spec.Identity, "synthetic.exe"} {
		if strings.Contains(log, value) {
			t.Fatal("log contains input")
		}
	}
	if strings.Count(log, " turn-start\n") != 4 || !strings.Contains(log, " permission-allowed\n") || !strings.Contains(log, " permission-denied\n") {
		t.Fatal(log)
	}
}

func TestWindowsGateOfflineGrace(t *testing.T) {
	if !runFilteredNode(t) {
		return
	}
	s := syntheticSession(t)
	s.operations.Grace = 100 * time.Millisecond
	h := sessionHarness(t, s)
	client, conn := sessionClient(t, h, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	a := testAccount
	spec := cliworker.NodeTurnSpec{ID: "waiting", User: a.User, Identity: a.Identity, CLI: cliworker.Claude, Conversation: 12, Session: "session", Prompt: "synthetic prompt", ToolsToken: strings.Repeat("b", 64), TTLMillis: 25000}
	if _, err := client.StartNodeTurn(ctx, spec); err != nil {
		t.Fatal(err)
	}
	awaitGate(t, "waiting for permission", func() bool {
		q, err := client.NodePermissions(ctx, a, spec.Conversation)
		return err == nil && len(q) == 1
	})
	_ = conn.Close()
	awaitGate(t, "grace expired", func() bool { return logContains(s, "turn-stopped") })
	client, _ = sessionClient(t, h, 2)
	awaitGate(t, "ended turn", func() bool {
		info, err := client.NodeTurn(ctx, a, spec.ID)
		return err == nil && info.Over
	})
	if attached, err := client.StartNodeTurn(ctx, spec); err != nil || !attached {
		t.Fatal("restarted a cancelled turn", attached, err)
	}
	if q, err := client.NodePermissions(ctx, a, spec.Conversation); err != nil || len(q) != 0 {
		t.Fatal("permission after expiration", err)
	}
}
