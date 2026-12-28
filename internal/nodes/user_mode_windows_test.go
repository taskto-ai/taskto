package nodes

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/privcheck"
	"taskto.ai/taskto/internal/winsec"
)

type windowsReports struct {
	mu    sync.Mutex
	lines []string
}

func (r *windowsReports) add(line string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lines = append(r.lines, line)
}

func (r *windowsReports) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.lines...)
}

func userSessionLog(state *NodeState) string {
	f, err := state.policy().Open(filepath.Join(state.Path, "logs"), "session.log")
	if err != nil {
		return ""
	}
	defer func() { _ = f.Close() }()
	data, _ := io.ReadAll(f)
	return string(data)
}

func scratchNodeState(t *testing.T) *NodeState { return windowsUserState(t) }

func windowsUserState(t *testing.T) *NodeState {
	t.Helper()
	base := windowsState(t)
	state, err := openNodeStateAt(base.dir, base.policy.Owner)
	if err != nil {
		t.Fatal(err)
	}
	return state
}

func windowsUserHost(state *NodeState) (userHost, *windowsReports) {
	seen := &windowsReports{}
	return userHost{
		state:      state,
		privileges: func() error { return nil },
		protected:  func() error { return nil },
		endpoint:   productionTunnelEndpoint(),
		report:     seen.add,
	}, seen
}

func windowsProgram(t *testing.T, state *NodeState, name string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if err := state.policy().WriteNew(state.Path, name, body); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(state.Path, name)
}

func writeWindowsRecord(t *testing.T, state *NodeState, record gateRecord) {
	t.Helper()
	if err := state.store().write(record.encode()); err != nil {
		t.Fatal(err)
	}
}

func windowsUserRecord() gateRecord {
	return gateRecord{credential: testCredential(), server: "https://taskto.example", account: testAccount}
}

func widenToEveryone(t *testing.T, path string) {
	t.Helper()
	sd, err := windows.SecurityDescriptorFromString("D:PAI(A;;FA;;;WD)")
	if err != nil {
		t.Fatal(err)
	}
	acl, _, err := sd.DACL()
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil); err != nil {
		t.Fatal(err)
	}
}

func TestWindowsUserStateIsPrivateAndTheCredentialIsAPrivateFileOfThePerson(t *testing.T) {
	state := windowsUserState(t)
	if err := state.policy().CheckDir(state.Path); err != nil {
		t.Fatal(err)
	}
	if got, want := filepath.Base(state.Path), "node"; got != want || filepath.Base(filepath.Dir(state.Path)) != "taskto" {
		t.Fatalf("the state path is %q", state.Path)
	}
	store := state.store()
	if _, got := store.load(); got != recordUnpaired {
		t.Fatalf("a new state is %v", got)
	}
	writeWindowsRecord(t, state, windowsUserRecord())
	record, got := store.load()
	if got != recordPaired || record != windowsUserRecord() {
		t.Fatalf("the record: %v %v", record, got)
	}
	if store.write(windowsUserRecord().encode()) == nil {
		t.Fatal("a second pairing replaced the credential")
	}
	path := filepath.Join(state.Path, "credential")
	widenToEveryone(t, path)
	if _, got := store.load(); got != recordUnknown {
		t.Fatalf("a credential that everyone can read is %v", got)
	}
}

func TestWindowsUserRecordIsUnknownForALinkedCredentialAndForADirectory(t *testing.T) {
	state := windowsUserState(t)
	writeWindowsRecord(t, state, windowsUserRecord())
	link := filepath.Join(state.Path, "second")
	if err := os.Link(filepath.Join(state.Path, "credential"), link); err != nil {
		t.Fatal(err)
	}
	if _, got := state.store().load(); got != recordUnknown {
		t.Fatalf("a credential with two links is %v", got)
	}
	other := windowsUserState(t)
	if err := other.policy().EnsureDir(filepath.Join(other.Path, "credential")); err != nil {
		t.Fatal(err)
	}
	if _, got := other.store().load(); got != recordUnknown {
		t.Fatalf("a credential that is a directory is %v", got)
	}
}

func TestWindowsUserNothingIsDialledWhenTheCredentialIsNotUsable(t *testing.T) {
	state := windowsUserState(t)
	writeWindowsRecord(t, state, windowsUserRecord())
	widenToEveryone(t, filepath.Join(state.Path, "credential"))
	host, _ := windowsUserHost(state)
	dialled := false
	tunnel := host.tunnel(state.store())
	tunnel.dial = func(context.Context, gateRecord) (net.Conn, error) {
		dialled = true
		return nil, errors.New("dialled")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	left, right := net.Pipe()
	defer left.Close()
	defer right.Close()
	_ = tunnel.run(ctx, left)
	if dialled {
		t.Fatal("a node with an unusable credential dialled")
	}
}

func TestWindowsUserServeRefusesWhenThePrivilegeCheckFailsOrAProtectedInstallExists(t *testing.T) {
	state := windowsUserState(t)
	host, _ := windowsUserHost(state)
	swept := false
	opts := NodeOptions{state: state, Sweep: func() error { swept = true; return nil }}
	want := errors.New("elevated")
	host.privileges = func() error { return want }
	err := serveUserMode(t.Context(), opts, host)
	var permanent *PermanentError
	if !errors.Is(err, want) || !errors.As(err, &permanent) || swept {
		t.Fatalf("serve with a failing privilege check: %v, swept %v", err, swept)
	}
	req := testPairRequest()
	if err := pairUserOn(t.Context(), host, req.Server, req.Code, req.Name, func(string) {}, nil); !errors.Is(err, want) {
		t.Fatalf("pair with a failing privilege check: %v", err)
	}
	host.privileges = func() error { return nil }
	host.protected = func() error { return errUserModeProtected }
	if err := serveUserMode(t.Context(), opts, host); !errors.Is(err, errUserModeProtected) || swept {
		t.Fatalf("serve beside a protected install: %v, swept %v", err, swept)
	}
	if err := unpairUserOn(host, func(string) {}); !errors.Is(err, errUserModeProtected) {
		t.Fatalf("unpair beside a protected install: %v", err)
	}
}

func TestWindowsUserProtectedInstallIsFoundByItsDirectories(t *testing.T) {
	parent := t.TempDir()
	if err := refuseProtectedAt(parent); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"node", "node-gate"} {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := refuseProtectedAt(dir); !errors.Is(err, errUserModeProtected) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestWindowsUserRealPrivilegeCheckRefusesTheElevatedRunner(t *testing.T) {
	token := windows.GetCurrentProcessToken()
	if !privcheck.Administrator(token) {
		t.Skip("the test process is not elevated")
	}
	host := productionUserHost(&NodeState{})
	if err := host.privileges(); err == nil {
		t.Fatal("an elevated token was admitted")
	}
}

func TestWindowsUserASecondServeExitsOnTheInstanceLockAndSweepsNothing(t *testing.T) {
	state := windowsUserState(t)
	host, _ := windowsUserHost(state)
	ctx, cancel := context.WithCancel(t.Context())
	first := make(chan error, 1)
	go func() { first <- serveUserMode(ctx, NodeOptions{state: state}, host) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-first:
			_ = err
		case <-time.After(10 * time.Second):
			t.Error("the first serve stayed up")
		}
	})
	eventually(t, "the first serve's status", func() bool {
		f, err := state.policy().Open(state.Path, "status.json")
		if err != nil {
			return false
		}
		_ = f.Close()
		return true
	})
	if release, err := host.lockServe(); !errors.Is(err, errServeRunning) {
		if err == nil {
			release()
		}
		t.Fatalf("the first serve does not hold the lock: %v", err)
	}
	swept := false
	err := serveUserMode(t.Context(), NodeOptions{state: state, Sweep: func() error { swept = true; return nil }}, host)
	if !errors.Is(err, errServeRunning) || swept {
		t.Fatalf("a second serve: %v, swept %v", err, swept)
	}
	if err := unpairUserOn(host, func(string) {}); !errors.Is(err, errServeRunning) {
		t.Fatalf("unpair while serve runs: %v", err)
	}
}

func TestWindowsUserStatusNamesTheServerAndTheComputerAndAProtectedOneDoesNot(t *testing.T) {
	state := windowsUserState(t)
	for name, gate := range map[string]*windowsGate{"user": state.store(), "protected": windowsState(t)} {
		if err := gate.writeStatus(GateStatus{Server: "https://taskto.example", Tunnel: TunnelConnected, Written: clockBase, Node: 7}); err != nil {
			t.Fatal(err)
		}
		f, err := gate.policy.Open(gate.dir, "status.json")
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(f)
		_ = f.Close()
		if err != nil {
			t.Fatal(err)
		}
		named := strings.Contains(string(data), `"server":"https://taskto.example"`) && strings.Contains(string(data), `"node":7`)
		silent := !strings.Contains(string(data), "server") && !strings.Contains(string(data), "node")
		if name == "user" && !named || name == "protected" && !silent {
			t.Errorf("%s: %s", name, data)
		}
	}
}

func TestWindowsUserUnpairRemovesARejectedPairingSoANewOneIsAccepted(t *testing.T) {
	state := windowsUserState(t)
	host, _ := windowsUserHost(state)
	writeWindowsRecord(t, state, windowsUserRecord())
	if err := state.store().writeStatus(GateStatus{Tunnel: TunnelRevoked, Written: time.Now()}); err != nil {
		t.Fatal(err)
	}
	var said []string
	if err := unpairUserOn(host, func(line string) { said = append(said, line) }); err != nil || len(said) != 1 || said[0] != unpairedMessage {
		t.Fatalf("unpair: %v %v", err, said)
	}
	if _, got := state.store().load(); got != recordUnpaired {
		t.Fatalf("after unpair the record is %v", got)
	}
	if _, err := state.policy().Open(state.Path, "status.json"); !errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		t.Fatalf("the status file is left: %v", err)
	}
	if err := unpairUserOn(host, func(string) {}); err != nil {
		t.Fatalf("a second unpair: %v", err)
	}
}

func TestWindowsUserSweepRemovesWhatATurnLeftInItsTempFolderAndNothingElse(t *testing.T) {
	state := windowsUserState(t)
	policy := state.policy()
	if err := sweepTurnTemps(state); err != nil {
		t.Fatalf("a state with no work folder: %v", err)
	}
	account := filepath.Join(state.Path, "work", "abc")
	left := filepath.Join(account, "tmp", "left")
	keep := filepath.Join(account, "c1")
	for _, dir := range []string{filepath.Join(state.Path, "work"), account, filepath.Join(account, "tmp"), left, keep} {
		if err := policy.EnsureDir(dir); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(left, "x.txt"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := sweepTurnTemps(state); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(left); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the leftover is kept: %v", err)
	}
	if err := policy.CheckDir(keep); err != nil {
		t.Fatalf("a conversation folder was touched: %v", err)
	}
}

func TestWindowsUserOptionsSweepThroughTheirState(t *testing.T) {
	state := windowsUserState(t)
	opts := NewNodeOptions(state)
	if opts.Sweep == nil || opts.state != state {
		t.Fatal("the options are not bound to the state")
	}
	if err := opts.Sweep(); err != nil {
		t.Fatal(err)
	}
}

func windowsThrough(t *testing.T, client http.RoundTripper, method, path, body string) (int, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, "http://node"+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var out bytes.Buffer
	_, _ = out.ReadFrom(resp.Body)
	return resp.StatusCode, out.String()
}

type windowsUserRun struct {
	e      *tunnelEnv
	state  *NodeState
	node   PairedNode
	ended  chan error
	cancel context.CancelFunc
	seen   *windowsReports
}

func startWindowsUser(t *testing.T, e *tunnelEnv, state *NodeState, opts NodeOptions) *windowsUserRun {
	t.Helper()
	host, seen := windowsUserHost(state)
	return startWindowsHost(t, e, host, seen, opts)
}

func startWindowsHost(t *testing.T, e *tunnelEnv, host userHost, seen *windowsReports, opts NodeOptions) *windowsUserRun {
	t.Helper()
	state := host.state
	ctx, cancel := context.WithCancel(t.Context())
	run := &windowsUserRun{e: e, state: state, ended: make(chan error, 1), cancel: cancel, seen: seen}
	go func() { run.ended <- serveUserMode(ctx, opts, host) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-run.ended:
			_ = err
		case <-time.After(20 * time.Second):
			t.Error("the node did not stop")
		}
	})
	var phrases []string
	if err := pairUserOn(ctx, host, e.srv.URL, e.code(1), "laptop", func(line string) { phrases = append(phrases, line) }, redeemUserPairing); err != nil {
		t.Fatal(err)
	}
	var id int64
	var phrase, identity string
	if err := e.s.db.QueryRow(`SELECT id, phrase FROM nodes ORDER BY id DESC LIMIT 1`).Scan(&id, &phrase); err != nil {
		t.Fatal(err)
	}
	if len(phrases) == 0 || !strings.Contains(phrases[0], phrase) {
		t.Fatalf("the check phrase %q was not shown: %v", phrase, phrases)
	}
	if err := e.s.db.QueryRow(`SELECT cli_identity FROM users WHERE id=1`).Scan(&identity); err != nil {
		t.Fatal(err)
	}
	body := `{"password":"` + testPassword + `","workspaces":[1,3]}`
	if w := e.request("POST", "/api/me/nodes/"+strconv.FormatInt(id, 10)+"/confirm", body, 1, owner); w.Code != http.StatusNoContent {
		t.Fatalf("confirm: %d %s", w.Code, w.Body)
	}
	run.node = PairedNode{NodeID: id, UserID: 1, Identity: identity}
	deadline := time.Now().Add(20 * time.Second)
	for !e.s.Online(id) {
		select {
		case err := <-run.ended:
			t.Fatalf("the node ended: %v; reports %v", err, run.seen.snapshot())
		default:
		}
		if time.Now().After(deadline) {
			status := ""
			if f, err := state.policy().Open(state.Path, "status.json"); err == nil {
				data, _ := io.ReadAll(f)
				_ = f.Close()
				status = string(data)
			}
			t.Fatalf("timed out waiting for the computer's tunnel: reports %v status %s", run.seen.snapshot(), status)
		}
		time.Sleep(10 * time.Millisecond)
	}
	return run
}

func TestWindowsUserNodePairsThroughTheServersRoutesAndConnectsAsThePerson(t *testing.T) {
	if !runFilteredNode(t) {
		return
	}
	e := newTunnelEnv(t, envOptions{unpaired: true})
	state := windowsUserState(t)
	run := startWindowsUser(t, e, state, NodeOptions{state: state, Program: windowsProgram(t, state, "claude.exe")})
	client := e.s.Client(run.node.UserID, run.node.NodeID)
	status, body := windowsThrough(t, client, http.MethodGet, "/health", "")
	var health cliworker.NodeHealth
	if status != http.StatusOK || json.Unmarshal([]byte(body), &health) != nil || health.Protocol != pairProtocol {
		t.Fatalf("health through the tunnel: %d %s", status, body)
	}
	if !health.CLIs[cliworker.Claude].Found {
		t.Fatalf("the node does not report the Claude Code it can sign in: %+v", health.CLIs)
	}
	browserReq, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://node/browser/users/"+strconv.FormatInt(run.node.UserID, 10), nil)
	if err != nil {
		t.Fatal(err)
	}
	browserReq.Header.Set(IdentityHeader, run.node.Identity)
	browserReply, err := client.RoundTrip(browserReq)
	if err != nil {
		t.Fatal(err)
	}
	browserBody, _ := io.ReadAll(browserReply.Body)
	_ = browserReply.Body.Close()
	if browserReply.StatusCode != http.StatusOK || !strings.Contains(string(browserBody), `"testing"`) {
		t.Fatalf("the browser's status through the tunnel: %d %s", browserReply.StatusCode, browserBody)
	}
	if listed := e.listed(1, run.node.NodeID); listed.Install != InstallUser || !listed.Confirmed || !listed.Online {
		t.Fatalf("the computer as the server lists it: %+v", listed)
	}
	rows, err := audit.List(t.Context(), e.s.db, audit.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	paired := 0
	for _, row := range rows {
		if row.Action == audit.NodePaired {
			paired++
			if row.Details["install"] != InstallUser {
				t.Errorf("node_paired details: %v", row.Details)
			}
		}
	}
	if paired != 1 {
		t.Fatalf("%d node_paired events", paired)
	}
	if err := state.policy().CheckDir(state.Path); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the status file to say connected", func() bool {
		f, err := state.policy().Open(state.Path, "status.json")
		if err != nil {
			return false
		}
		defer f.Close()
		data, _ := io.ReadAll(f)
		return bytes.Contains(data, []byte(TunnelConnected))
	})
	record, got := state.store().load()
	if got != recordPaired || record.server != e.srv.URL {
		t.Fatalf("the record is %v", got)
	}
	eventuallyWithin(t, 10*time.Second, "the session log to say online", func() bool {
		return strings.Contains(userSessionLog(state), " online\n")
	})
	log := userSessionLog(state)
	if !strings.Contains(log, " started\n") || strings.Contains(log, record.credential) {
		t.Fatalf("the session log: %q", log)
	}
}

func TestWindowsUserTurnRunsTheCLIAsThePersonAndARevokeEndsItAtOnce(t *testing.T) {
	if !runFilteredNode(t) {
		return
	}
	e := newTunnelEnv(t, envOptions{unpaired: true})
	var tools sync.Mutex
	var relayed [][]byte
	e.s.SetTools(func(_ context.Context, _ int64, _ string) (http.Handler, error) {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			message, _ := io.ReadAll(io.LimitReader(r.Body, 4096))
			tools.Lock()
			relayed = append(relayed, message)
			tools.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"ok":true}`)
		}), nil
	})
	state := windowsUserState(t)
	program := windowsProgram(t, state, "synthetic.exe")
	run := startWindowsUser(t, e, state, NodeOptions{state: state, Program: program})
	remote, err := e.s.Remote(run.node.UserID, run.node.NodeID)
	if err != nil {
		t.Fatal(err)
	}
	a := cliowner.Account{User: run.node.UserID, Identity: run.node.Identity}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	spec := cliworker.NodeTurnSpec{ID: "first", User: a.User, Identity: a.Identity, CLI: cliworker.Claude, Conversation: 17, Session: "session", Prompt: "synthetic prompt", Permissions: cliworker.Ask, ToolsToken: strings.Repeat("b", 64), TTLMillis: 50000}
	seed, err := remote.FilesPut(ctx, a, spec.Conversation, cliworker.DefaultFileLimits(), nil, testWindowsArchive(t, "space/private.txt"))
	if err != nil || len(seed.Written) != 1 {
		t.Fatal("seed", err)
	}
	if attached, err := remote.StartNodeTurn(ctx, spec); err != nil || attached {
		t.Fatal("start", attached, err)
	}
	var question string
	awaitGate(t, "the approval question", func() bool {
		qs, err := remote.NodePermissions(ctx, a, spec.Conversation)
		if err != nil || len(qs) != 1 {
			return false
		}
		question = qs[0].ID
		return qs[0].Turn == spec.ID
	})
	if err := remote.NodeAnswer(ctx, a, spec.Conversation, question, true); err != nil {
		t.Fatal(err)
	}
	guard := cliworker.NewNodeEventGuard(spec.CLI, spec.Session, "", nil)
	for after := 0; ; {
		events, done, next, err := remote.NodeEventsUpTo(ctx, a, spec.ID, after, guard)
		if err != nil {
			t.Fatal(err)
		}
		if done {
			if last := events[len(events)-1]; last.Status != cliworker.StatusOK || last.Text != "allow" {
				t.Fatal(last)
			}
			break
		}
		after = next
	}
	tools.Lock()
	got := slices.Clone(relayed)
	tools.Unlock()
	if len(got) != 1 || string(got[0]) != relayMessage {
		t.Fatalf("the tool call did not reach the server through the in-process link: %q", got)
	}
	log := userSessionLog(state)
	record, _ := state.store().load()
	for _, value := range []string{record.credential, spec.ToolsToken, spec.Prompt, "private.txt"} {
		if strings.Contains(log, value) {
			t.Fatalf("the session log holds %q", value)
		}
	}

	spec.ID = "second"
	if _, err := remote.StartNodeTurn(ctx, spec); err != nil {
		t.Fatal(err)
	}
	awaitGate(t, "the second question", func() bool {
		qs, err := remote.NodePermissions(ctx, a, spec.Conversation)
		return err == nil && len(qs) == 1 && qs[0].Turn == spec.ID
	})
	if err := e.s.Revoke(t.Context(), run.node.UserID, run.node.NodeID); err != nil {
		t.Fatal(err)
	}
	awaitGate(t, "the revoked computer's turn to end", func() bool {
		return strings.Count(userSessionLog(state), " turn-stopped\n") >= 1
	})
	if _, got := state.store().load(); got != recordPaired {
		t.Fatalf("a revoked node keeps its record until the person removes it: %v", got)
	}
}

func TestWindowsUserPairWaitsForTheServeLoopsBriefHoldOfTheRecordLock(t *testing.T) {
	state := windowsUserState(t)
	store := state.store()
	held, err := store.lock()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.lock(); !errors.Is(err, errGatePairBusy) {
		t.Fatalf("the plain lock must refuse while held: %v", err)
	}
	time.AfterFunc(150*time.Millisecond, held)
	unlock, err := lockWithin(t.Context(), store, pairLockWait)
	if err != nil {
		t.Fatalf("a pairing must wait out a brief hold: %v", err)
	}
	unlock()
}

func TestUserModeStateIsFoundByItsCredential(t *testing.T) {
	root := t.TempDir()
	if found, err := userModeStateAt(root); found || err != nil {
		t.Fatal(found, err)
	}
	dir := filepath.Join(root, "taskto", "node")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if found, err := userModeStateAt(root); found || err != nil {
		t.Fatal("an empty state directory is not an install", found, err)
	}
	if err := os.WriteFile(filepath.Join(dir, windowsCredentialName), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if found, err := userModeStateAt(root); !found || err != nil {
		t.Fatal(found, err)
	}
}

func TestWindowsUserNodeIsNotRunningOnlyBecauseItsFolderChanges(t *testing.T) {
	state := windowsUserState(t)
	host, _ := windowsUserHost(state)
	folder, err := windows.UTF16PtrFromString(state.Path)
	if err != nil {
		t.Fatal(err)
	}
	changing, err := windows.CreateFile(folder, windows.FILE_WRITE_DATA,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = windows.CloseHandle(changing) }()
	if keeperRuns(t, keeperHost{state: state}) {
		t.Fatal("no keeper runs")
	}
	for name, lock := range map[string]func() (func(), error){"serve": host.lockServe, "update": state.lockUpdate} {
		unlock, err := lock()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if _, err := lock(); err == nil {
			t.Fatalf("%s: a held lock was taken twice", name)
		}
		unlock()
	}
}

func busyFolder(t *testing.T, path string) func() {
	t.Helper()
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	busy, err := windows.CreateFile(name, windows.DELETE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	return func() { _ = windows.CloseHandle(busy) }
}

func TestWindowsUserNodeTriesAgainWhenAnotherProgramUsesItsFolder(t *testing.T) {
	state := windowsUserState(t)
	host, _ := windowsUserHost(state)
	store := state.store()
	writeWindowsRecord(t, state, windowsUserRecord())
	free := busyFolder(t, state.Path)
	if _, got := store.load(); got != recordBusy {
		t.Fatalf("a busy folder parks the node: %v", got)
	}
	if _, err := store.lock(); !errors.Is(err, errGateFolderBusy) {
		t.Fatalf("the pairing lock: %v", err)
	}
	if _, err := host.lockServe(); err == nil || errors.Is(err, errServeRunning) {
		t.Fatalf("a busy folder reads as a running node: %v", err)
	}
	if running, err := keeperRunning(keeperHost{state: state}); running || !errors.Is(err, winsec.ErrFolderBusy) {
		t.Fatalf("the keeper check: %v %v", running, err)
	}
	if _, err := waitKeeperLock(state.policy(), state.Path, serveLockName, 100*time.Millisecond); !errors.Is(err, winsec.ErrFolderBusy) {
		t.Fatalf("the wait for the node: %v", err)
	}
	time.AfterFunc(3*time.Second, free)
	unlock, err := lockWithin(t.Context(), store, pairLockWait)
	if err != nil {
		t.Fatalf("a pairing must wait out a busy folder: %v", err)
	}
	unlock()
	if _, got := store.load(); got != recordPaired {
		t.Fatalf("the record after the folder is free: %v", got)
	}
}

func TestWindowsUserNodeTriesAgainWhenAnotherProgramHasItsRecordOpen(t *testing.T) {
	state := windowsUserState(t)
	writeWindowsRecord(t, state, windowsUserRecord())
	record, err := os.OpenFile(filepath.Join(state.Path, windowsCredentialName), os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, got := state.store().load()
	if err := record.Close(); err != nil {
		t.Fatal(err)
	}
	if got != recordBusy {
		t.Fatalf("a record open elsewhere parks the node: %v", got)
	}
}
