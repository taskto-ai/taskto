package nodes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/nodeterminals"
	"taskto.ai/taskto/internal/shellterm"
)

const windowsPairingCode = "AAAA-BBBB-CCCC-DDDD-EEEE-FFFF-GGGG-HHHH"

func quickWindowsTerminals(state *NodeState) NodeTerminalsFactory {
	return NewNodeTerminalsFactory(NodeTerminalsConfig{State: state, adjust: func(routes *nodeterminals.Config, _ *shellterm.Config) {
		routes.Check = 20 * time.Millisecond
		routes.Wait = 300 * time.Millisecond
	}})
}

func switchWindows(t *testing.T, state *NodeState, shell string) {
	t.Helper()
	if err := ChangeNodeSetting(state, "updates", UpdateOff, false); err != nil {
		t.Fatal(err)
	}
	if err := UseNodeShell(state, shell); err != nil {
		t.Fatal(err)
	}
	if err := SetNodeModel(state, testModel(t)); err != nil {
		t.Fatal(err)
	}
}

func wantWindowsSwitch(t *testing.T, state *NodeState, want bool, when string) {
	t.Helper()
	settings, err := LoadNodeSettings(state)
	if err != nil || settings.Terminals != want || !want && settings.Shell != "" {
		t.Fatalf("%s: %+v, want on %v, %v", when, settings, want, err)
	}
	model, on, err := NodeModel(state)
	if err != nil || on != want || model.Key.Set() != want {
		t.Fatalf("%s: the model %v, want %v, %v", when, on, want, err)
	}
	if _, found, err := readStateFile(state, nodeModelKeyFile, nodeModelKeyFile, nodeModelKeyMaxBytes); err != nil || found != want {
		t.Fatalf("%s: the model's key: %v %v", when, found, err)
	}
	if settings.Updates != UpdateOff {
		t.Fatalf("%s: the other settings changed: %+v", when, settings)
	}
}

func breakWindowsConfig(t *testing.T, state *NodeState) {
	t.Helper()
	if err := state.policy().Replace(state.Path, nodeConfigFile, []byte(`{"terminal":{"on":true},"nonsense":1}`)); err != nil {
		t.Fatal(err)
	}
}

type windowsShells struct {
	t       *testing.T
	state   *NodeState
	harness *gateHarness
	client  http.RoundTripper
	stop    func() error
	seq     int
}

func windowsTerminalNode(t *testing.T, idle *IdleProbe) *windowsShells {
	t.Helper()
	s := testWindowsSession(t)
	state := &NodeState{Path: filepath.Dir(s.dir), owner: s.policy.Owner}
	if err := adoptPairing(state, testMark); err != nil {
		t.Fatal(err)
	}
	s.terminals, s.idle = quickWindowsTerminals(state), idle
	h, end := startSession(t, s)
	stopped := false
	stop := func() error {
		if stopped {
			return nil
		}
		stopped = true
		return end()
	}
	t.Cleanup(func() { _ = stop() })
	return &windowsShells{t: t, state: state, harness: h, client: identified{h2Client(t, h.tunnel(1))}, stop: stop}
}

func (n *windowsShells) do(method, path, body string) (int, string) {
	n.t.Helper()
	return windowsThrough(n.t, n.client, method, path, body)
}

func (n *windowsShells) tryOpen(folder string) (int, string) {
	n.t.Helper()
	return n.do("POST", "/terminals", fmt.Sprintf(`{"user":%d,"kind":"shell","folder":%q,"cols":120,"rows":24}`, testAccount.User, folder))
}

func (n *windowsShells) open(folder string) string {
	n.t.Helper()
	status, body := n.tryOpen(folder)
	var opened nodeterminals.OpenReply
	if status != http.StatusOK || json.Unmarshal([]byte(body), &opened) != nil {
		n.t.Fatalf("open: %d %s", status, body)
	}
	n.seq = 0
	return opened.ID
}

func (n *windowsShells) typeIn(id, line string) {
	n.t.Helper()
	n.seq++
	if status, body := n.do("POST", fmt.Sprintf("/terminals/%s/input?user=%d&seq=%d", id, testAccount.User, n.seq), line+"\r"); status != http.StatusOK {
		n.t.Fatalf("input: %d %s", status, body)
	}
}

func (n *windowsShells) until(id, want string) {
	n.t.Helper()
	var body string
	for end := time.Now().Add(60 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		var status int
		if status, body = n.do("GET", fmt.Sprintf("/terminals/%s/output?user=%d&after=0", id, testAccount.User), ""); status != http.StatusOK {
			n.t.Fatalf("waiting for %q: %d %s", want, status, body)
		}
		if strings.Contains(body, want) {
			return
		}
	}
	n.t.Fatalf("never saw %q in %q", want, body)
}

func (n *windowsShells) endedAs(id, reason string) {
	n.t.Helper()
	var status int
	var body string
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if status, body = n.do("POST", "/terminals/"+id+"/renew", fmt.Sprintf(`{"user":%d}`, testAccount.User)); status == http.StatusGone && strings.Contains(body, `"reason":"`+reason+`"`) {
			return
		}
	}
	n.t.Fatalf("the shell did not end as %q: %d %s", reason, status, body)
}

func TestWindowsTerminalIsDrivenThroughTheNodesRoutesAndOffEndsIt(t *testing.T) {
	if !runFilteredNode(t) {
		return
	}
	n := windowsTerminalNode(t, nil)
	if status, body := n.tryOpen("home"); status != http.StatusForbidden || !strings.Contains(body, `"terminals_off"`) {
		t.Fatalf("an open with the switch off: %d %s", status, body)
	}
	switchWindows(t, n.state, "cmd")
	id := n.open("home")
	n.typeIn(id, "echo marker-%OS%")
	n.until(id, "marker-Windows_NT")
	if err := SetNodeTerminals(n.state, false); err != nil {
		t.Fatal(err)
	}
	time.Sleep(time.Second)
	if err := UseNodeShell(n.state, "powershell"); err != nil {
		t.Fatal(err)
	}
	n.endedAs(id, string(nodeterminals.EndedOff))
	id = n.open("home")
	n.typeIn(id, "echo \"next-$($PSVersionTable.PSEdition)-$(6*7)\"")
	n.until(id, "next-Desktop-42")
}

func TestWindowsTerminalRefusesASignIn(t *testing.T) {
	if !runFilteredNode(t) {
		return
	}
	n := windowsTerminalNode(t, nil)
	switchWindows(t, n.state, "cmd")
	status, body := n.do("POST", "/terminals", fmt.Sprintf(`{"user":%d,"kind":"sign_in","folder":"home","cli":"claude","slot":1,"cols":120,"rows":24}`, testAccount.User))
	if status != http.StatusNotImplemented || !strings.Contains(body, `"kind_unsupported"`) {
		t.Fatalf("a sign-in: %d %s", status, body)
	}
	if status, body := n.do("GET", fmt.Sprintf("/terminals?user=%d", testAccount.User), ""); status != http.StatusOK || !strings.Contains(body, `"terminals":[]`) {
		t.Fatalf("after the refusal: %d %s", status, body)
	}
}

func TestWindowsTerminalStartsInASharedFolderByItsIdOnly(t *testing.T) {
	if !runFilteredNode(t) {
		return
	}
	n := windowsTerminalNode(t, nil)
	switchWindows(t, n.state, "cmd")
	added, err := AddNodeFolder(n.state, sharedDirectory(t), "Work", false)
	if err != nil {
		t.Fatal(err)
	}
	id := n.open(added.ID)
	n.typeIn(id, "for %I in (.) do @echo at-%~nxI-end")
	n.until(id, "at-"+filepath.Base(added.Path)+"-end")
	for _, folder := range []string{"00000000000000aa", n.state.Path} {
		if status, body := n.tryOpen(folder); status == http.StatusOK {
			t.Fatalf("%s: %d %s", folder, status, body)
		}
	}
}

func TestWindowsTerminalEndsWithItsGrantAndItsNode(t *testing.T) {
	if !runFilteredNode(t) {
		return
	}
	n := windowsTerminalNode(t, nil)
	switchWindows(t, n.state, "cmd")
	id := n.open("home")
	n.harness.send(frameStop, stopNoGrant, nil)
	n.endedAs(id, "no_grant")
	n.open("home")
	records := filepath.Join(n.state.Path, "terminals")
	if left, err := filepath.Glob(filepath.Join(records, "*.json")); err != nil || len(left) != 1 {
		t.Fatalf("records of the running shells: %v %v", left, err)
	}
	if err := n.stop(); !errors.Is(err, errNodeLinkClosed) {
		t.Fatal(err)
	}
	if left, err := filepath.Glob(filepath.Join(records, "*.json")); err != nil || len(left) != 0 {
		t.Fatalf("the node stopped and left %v %v", left, err)
	}
}

func TestWindowsTerminalHoldsAnUpdateOff(t *testing.T) {
	if !runFilteredNode(t) {
		return
	}
	idle := &IdleProbe{}
	n := windowsTerminalNode(t, idle)
	switchWindows(t, n.state, "cmd")
	id := n.open("home")
	if _, ok := idle.Quiesce(); ok {
		t.Fatal("the node may restart under an open shell")
	}
	n.do("POST", "/terminals/"+id+"/close", fmt.Sprintf(`{"user":%d}`, testAccount.User))
	release, ok := idle.Quiesce()
	if !ok {
		t.Fatal("an idle node is not idle")
	}
	release()
}

func serveWindowsPairing(t *testing.T, s *windowsSession, state *NodeState, mark pairingMark) {
	t.Helper()
	built := make(chan error, 1)
	factory := quickWindowsTerminals(state)
	opts := NodeOptions{allowed: func() error { return nil }, state: &NodeState{root: filepath.Dir(filepath.Dir(state.Path)), owner: state.owner, Path: state.Path}, Terminals: func(account cliowner.Account, got pairingMark) (*nodeterminals.Terminals, error) {
		terminals, err := factory(account, got)
		built <- err
		return terminals, err
	}}
	gate, node := tcpPair(t)
	done := make(chan error, 1)
	go func() { done <- opts.serve(t.Context(), node, testAccount, mark) }()
	select {
	case err := <-built:
		if err != nil {
			t.Fatal(err)
		}
	case err := <-done:
		t.Fatalf("the node ended before its terminals were ready: %v", err)
	}
	_ = gate.Close()
	if err := <-done; !errors.Is(err, errNodeLinkClosed) {
		t.Fatalf("the node ended: %v", err)
	}
}

func TestWindowsTerminalsAreOffForAPairingTheNodeHasNotSeen(t *testing.T) {
	if !runFilteredNode(t) {
		return
	}
	s := testWindowsSession(t)
	_ = s.lock.Close()
	state := &NodeState{Path: filepath.Dir(s.dir), owner: s.policy.Owner}
	again := pairingMarkOf(strings.Repeat("A", pairCredentialLength))

	switchWindows(t, state, "cmd")
	serveWindowsPairing(t, s, state, testMark)
	wantWindowsSwitch(t, state, false, "switched on before the first pairing")

	switchWindows(t, state, "cmd")
	serveWindowsPairing(t, s, state, testMark)
	wantWindowsSwitch(t, state, true, "the same pairing after a restart")

	serveWindowsPairing(t, s, state, again)
	wantWindowsSwitch(t, state, false, "the same account, paired again")
}

func TestWindowsTerminalsDoNotStartWhenThePairingCannotBeChecked(t *testing.T) {
	state := windowsUserState(t)
	factory := quickWindowsTerminals(state)
	if terminals, err := factory(testAccount, pairingMark{}); !errors.Is(err, errNoPairingMark) || terminals != nil {
		t.Fatalf("with no mark: %v %v", terminals, err)
	}
	breakWindowsConfig(t, state)
	if terminals, err := factory(testAccount, testMark); err == nil || terminals != nil {
		t.Fatalf("with settings that can't be read: %v %v", terminals, err)
	}
	if _, err := os.Lstat(filepath.Join(state.Path, nodePairingFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the pairing counts as seen with the switch still on: %v", err)
	}
}

func pairWindows(t *testing.T, host userHost, credential string) error {
	t.Helper()
	redeem := func(context.Context, pairRequest) (pairedNode, error) {
		return pairedNode{credential: credential, phrase: "one two three", account: testAccount}, nil
	}
	return pairUserOn(t.Context(), host, "https://taskto.example", windowsPairingCode, "laptop", func(string) {}, redeem)
}

func TestWindowsTerminalsAreOffAfterPairingAndUnpairing(t *testing.T) {
	state := windowsUserState(t)
	host, seen := windowsUserHost(state)
	switchWindows(t, state, "cmd")
	if err := pairWindows(t, host, testCredential()); err != nil {
		t.Fatal(err)
	}
	wantWindowsSwitch(t, state, false, "switched on while unpaired")

	switchWindows(t, state, "cmd")
	if err := pairWindows(t, host, strings.Repeat("A", pairCredentialLength)); err == nil {
		t.Fatal("paired over a pairing")
	}
	wantWindowsSwitch(t, state, true, "after a refused pairing")

	if err := unpairUserOn(host, func(string) {}); err != nil {
		t.Fatal(err)
	}
	wantWindowsSwitch(t, state, false, "after unpair")

	writeWindowsRecord(t, state, windowsUserRecord())
	breakWindowsConfig(t, state)
	if err := unpairUserOn(host, func(string) {}); err != nil {
		t.Fatalf("broken settings keep the computer paired: %v", err)
	}
	if _, got := state.store().load(); got != recordUnpaired || !strings.Contains(strings.Join(seen.snapshot(), "\n"), "could not be switched off") {
		t.Fatalf("%v, said %q", got, seen.snapshot())
	}
}

func TestWindowsTerminalsAreOffAfterAnUninstallThatKeepsTheFiles(t *testing.T) {
	i, _ := testInstaller(t)
	if err := i.install(); err != nil {
		t.Fatal(err)
	}
	switchWindows(t, i.state, "cmd")
	if err := i.uninstall(false); err != nil {
		t.Fatal(err)
	}
	wantWindowsSwitch(t, i.state, false, "after uninstall")

	broken, probe := testInstaller(t)
	if err := broken.install(); err != nil {
		t.Fatal(err)
	}
	breakWindowsConfig(t, broken.state)
	if err := broken.uninstall(false); err != nil {
		t.Fatalf("broken settings stop the uninstall: %v", err)
	}
	if !strings.Contains(strings.Join(probe.said, "\n"), "could not be switched off") {
		t.Fatalf("said %q", probe.said)
	}
}

func TestWindowsTerminalShellIsAClosedChoiceMadeOnTheComputer(t *testing.T) {
	state := windowsUserState(t)
	for _, name := range []string{"", "bash", "CMD", "cmd.exe", `C:\Windows\System32\cmd.exe`} {
		if err := UseNodeShell(state, name); !errors.Is(err, errNodeShellName) {
			t.Errorf("%q: %v", name, err)
		}
	}
	if on, err := NodeTerminalsOn(state); on || err != nil {
		t.Fatalf("a refused shell switched terminals on: %v", err)
	}
	if shell, err := NodeShell(state); err != nil || shell != shellterm.DefaultShell {
		t.Fatalf("%q %v", shell, err)
	}
	for text, want := range map[string]NodeSettings{
		`{"terminal":{"on":true}}`:                 {Terminals: true},
		`{"terminal":{"on":true,"shell":"cmd"}}`:   {Terminals: true, Shell: "cmd"},
		`{"terminal":{"on":false,"shell":"pwsh"}}`: {Shell: "pwsh"},
	} {
		if got, err := parseNodeConfig([]byte(text)); err != nil || got.Terminals != want.Terminals || got.Shell != want.Shell {
			t.Errorf("%s: %+v %v", text, got, err)
		}
	}
	for _, text := range []string{
		`{"terminal":{"shell":"cmd"}}`, `{"terminal":{"on":true,"shell":"bash"}}`, `{"terminal":{"on":true,"shell":""}}`, `{"terminal":{"on":true,"shell":null}}`,
		`{"terminal":{"on":true,"shell":"cmd","args":"/c"}}`, `{"terminal":{"on":"true"}}`,
	} {
		if got, err := parseNodeConfig([]byte(text)); err == nil {
			t.Errorf("%s is accepted: %+v", text, got)
		}
	}
}

func TestWindowsTerminalsOfAnEarlierRunAreSweptBeforeTheTurns(t *testing.T) {
	state := windowsUserState(t)
	records := filepath.Join(state.Path, "terminals")
	if err := state.policy().EnsureDir(records); err != nil {
		t.Fatal(err)
	}
	stale := strings.Repeat("a", 32) + ".json"
	if err := state.policy().Replace(records, stale, []byte("{}")); err != nil {
		t.Fatal(err)
	}
	opts := NewNodeOptions(state)
	if opts.Terminals == nil {
		t.Fatal("the node has no terminals")
	}
	if err := opts.Sweep(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(records, stale)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the record of an earlier run is still there: %v", err)
	}
}

func TestWindowsTerminalDoctorSaysWhetherTheSwitchIsOn(t *testing.T) {
	i, _ := testInstaller(t)
	if err := i.install(); err != nil {
		t.Fatal(err)
	}
	holdKeeper(t, i)
	if out, err := doctorOutput(t, i); err != nil || !strings.Contains(out, "not-checked terminal\n") {
		t.Fatalf("off: %v\n%s", err, out)
	}
	switchWindows(t, i.state, "cmd")
	if out, err := doctorOutput(t, i); err != nil || !strings.Contains(out, "ok terminal\n") {
		t.Fatalf("on: %v\n%s", err, out)
	}
	breakWindowsConfig(t, i.state)
	if out, err := doctorOutput(t, i); err == nil || !strings.Contains(out, "failed terminal\n") {
		t.Fatalf("unreadable: %v\n%s", err, out)
	}
}

func TestWindowsTerminalOpensForThePairedServer(t *testing.T) {
	if !runFilteredNode(t) {
		return
	}
	e := newTunnelEnv(t, envOptions{unpaired: true})
	state := windowsUserState(t)
	run := startWindowsUser(t, e, state, NodeOptions{state: state, Terminals: quickWindowsTerminals(state)})
	switchWindows(t, state, "powershell")
	user := strconv.FormatInt(run.node.UserID, 10)
	client := e.s.Client(run.node.UserID, run.node.NodeID)
	through := func(method, path, body string) (int, string) {
		req, err := http.NewRequestWithContext(t.Context(), method, "http://node"+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set(IdentityHeader, run.node.Identity)
		resp, err := client.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		data, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(data)
	}
	status, body := through("POST", "/terminals", `{"user":`+user+`,"kind":"shell","folder":"home","cols":120,"rows":24}`)
	var opened nodeterminals.OpenReply
	if status != http.StatusOK || json.Unmarshal([]byte(body), &opened) != nil {
		t.Fatalf("open: %d %s", status, body)
	}
	at := "/terminals/" + opened.ID
	if status, body := through("POST", at+"/input?user="+user+"&seq=1", "echo \"far-$(6*7)\"\r"); status != http.StatusOK {
		t.Fatalf("input: %d %s", status, body)
	}
	for end := time.Now().Add(60 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if _, body = through("GET", at+"/output?user="+user+"&after=0", ""); strings.Contains(body, "far-42") {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("never saw the reply in %q", body)
		}
	}
	if err := unpairUserOn(userHostOf(state), func(string) {}); !errors.Is(err, errServeRunning) {
		t.Fatalf("unpaired under a running node: %v", err)
	}
	if err := e.s.Revoke(t.Context(), run.node.UserID, run.node.NodeID); err != nil {
		t.Fatal(err)
	}
	records := filepath.Join(state.Path, "terminals", "*.json")
	eventuallyWithin(t, 15*time.Second, "the shell to end", func() bool {
		left, err := filepath.Glob(records)
		return err == nil && len(left) == 0
	})
}

func userHostOf(state *NodeState) userHost {
	host, _ := windowsUserHost(state)
	return host
}

func TestWindowsTerminalSwitchIsReadWhileFilesAroundItAreReplaced(t *testing.T) {
	state := windowsUserState(t)
	switchWindows(t, state, "cmd")
	home := filepath.Dir(filepath.Dir(filepath.Dir(state.Path)))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var writers sync.WaitGroup
	again := func(write func() error) {
		writers.Go(func() {
			for ctx.Err() == nil {
				_ = write()
			}
		})
	}
	again(func() error { return state.policy().Replace(state.Path, "status.json", []byte("{}")) })
	again(func() error { return changeNodeSettings(state, func(*NodeSettings) error { return nil }) })
	again(func() error {
		if err := os.WriteFile(filepath.Join(home, "new"), nil, 0o600); err != nil {
			return err
		}
		return os.Rename(filepath.Join(home, "new"), filepath.Join(home, "saved"))
	})
	reads, failed := 0, map[string]int{}
	for ; ctx.Err() == nil; reads++ {
		if on, err := NodeTerminalsOn(state); !on || err != nil {
			failed[fmt.Sprint(err)]++
		}
	}
	writers.Wait()
	if len(failed) != 0 || reads < 50 {
		t.Fatalf("%d reads, failed %v", reads, failed)
	}
}

func TestWindowsTerminalSwitchAndTheSessionsLogAreWrittenAtTheSameTime(t *testing.T) {
	const enough = 40
	s := testWindowsSession(t)
	state := &NodeState{Path: filepath.Dir(s.dir), owner: s.policy.Owner}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	var saves, lines atomic.Int64
	writing := func() bool { return ctx.Err() == nil && (saves.Load() < enough || lines.Load() < enough) }
	unsaved := map[string]int{}
	var saving sync.WaitGroup
	saving.Go(func() {
		for ; writing(); saves.Add(1) {
			if err := SetNodeTerminals(state, saves.Load()%2 == 0); err != nil {
				unsaved[err.Error()]++
			}
		}
	})
	lost := map[string]int{}
	for ; writing(); lines.Add(1) {
		if err := s.record("online"); err != nil {
			lost[err.Error()]++
		}
	}
	saving.Wait()
	if len(lost)+len(unsaved) != 0 || ctx.Err() != nil {
		t.Fatalf("%d lines, lost %v; %d saves, failed %v; %v", lines.Load(), lost, saves.Load(), unsaved, ctx.Err())
	}
}

func TestWindowsTerminalSwitchBeingSavedDoesNotHoldUpTheSessionsLog(t *testing.T) {
	s := testWindowsSession(t)
	if err := s.record("started"); err != nil {
		t.Fatal(err)
	}
	folder, err := windows.UTF16PtrFromString(filepath.Dir(s.dir))
	if err != nil {
		t.Fatal(err)
	}
	saving, err := windows.CreateFile(folder, windows.FILE_WRITE_DATA,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = windows.CloseHandle(saving) }()
	if err := s.record("online"); err != nil {
		t.Fatalf("a line of the log was lost while the folder above was being written: %v", err)
	}
}
