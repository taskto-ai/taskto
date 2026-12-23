//go:build linux || darwin

package nodes

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/net/websocket"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/deskterm"
	"taskto.ai/taskto/internal/nodeterminals"
	"taskto.ai/taskto/internal/shellterm"
)

func realTempDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func testTerminals(t *testing.T, state *NodeState, home string) NodeTerminalsFactory {
	t.Helper()
	return NewNodeTerminalsFactory(NodeTerminalsConfig{State: state, adjust: func(routes *nodeterminals.Config, shells *shellterm.Config) {
		shells.Scope = ""
		shells.Account = shellterm.Account{Name: "person", Home: home, Shell: "/bin/sh"}
		routes.Open = startingFolder(NewFolderSource(state.Root, state.Path), shells.Account)
		routes.Check = 20 * time.Millisecond
		routes.Wait = 300 * time.Millisecond
	}})
}

type remoteShell struct {
	a     *activation
	id    string
	seq   int
	after int64
}

func (a *activation) openShell(folder string) *remoteShell {
	a.t.Helper()
	status, body := a.through("POST", "/terminals", fmt.Sprintf(`{"user":%d,"kind":"shell","folder":%q,"cols":80,"rows":24}`, a.node.UserID, folder))
	var opened nodeterminals.OpenReply
	if status != http.StatusOK || json.Unmarshal([]byte(body), &opened) != nil {
		a.t.Fatalf("open: %d %s", status, body)
	}
	return &remoteShell{a: a, id: opened.ID}
}

func (s *remoteShell) typeIn(text string) {
	s.a.t.Helper()
	s.seq++
	if status, body := s.a.through("POST", fmt.Sprintf("/terminals/%s/input?user=%d&seq=%d", s.id, s.a.node.UserID, s.seq), text); status != http.StatusOK {
		s.a.t.Fatalf("input: %d %s", status, body)
	}
}

func (s *remoteShell) read() (string, *nodeterminals.Refusal) {
	s.a.t.Helper()
	req, err := http.NewRequestWithContext(s.a.t.Context(), "GET", fmt.Sprintf("http://node/terminals/%s/output?user=%d&after=%d", s.id, s.a.node.UserID, s.after), nil)
	if err != nil {
		s.a.t.Fatal(err)
	}
	resp, err := s.a.s.Client(s.a.node.UserID, s.a.node.NodeID).RoundTrip(req)
	if err != nil {
		s.a.t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		s.a.t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		var refused nodeterminals.Refusal
		if err := json.Unmarshal(data, &refused); err != nil {
			s.a.t.Fatalf("%d %s", resp.StatusCode, data)
		}
		return "", &refused
	}
	start, err := strconv.ParseInt(resp.Header.Get(nodeterminals.StartHeader), 10, 64)
	if err != nil {
		s.a.t.Fatal(err)
	}
	s.after = start + int64(len(data))
	return string(data), nil
}

func (s *remoteShell) until(want string) string {
	s.a.t.Helper()
	var seen strings.Builder
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); {
		data, refused := s.read()
		if refused != nil {
			s.a.t.Fatalf("waiting for %q: %+v", want, *refused)
		}
		seen.WriteString(data)
		if strings.Contains(seen.String(), want) {
			return seen.String()
		}
	}
	s.a.t.Fatalf("never saw %q", want)
	return ""
}

func shellGone(t *testing.T, pid string) func() bool {
	t.Helper()
	n, err := strconv.Atoi(pid)
	if err != nil {
		t.Fatalf("%q is no process number", pid)
	}
	return func() bool {
		return errors.Is(syscall.Kill(n, 0), syscall.ESRCH)
	}
}

var shownPID = regexp.MustCompile(`pid-([0-9]+)-end`)

func (s *remoteShell) pid() string {
	s.a.t.Helper()
	s.typeIn("echo pid-$$-end\n")
	var seen strings.Builder
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); {
		data, refused := s.read()
		if refused != nil {
			s.a.t.Fatalf("waiting for the shell's number: %+v", *refused)
		}
		seen.WriteString(data)
		if found := shownPID.FindStringSubmatch(seen.String()); found != nil {
			return found[1]
		}
	}
	s.a.t.Fatalf("the shell never said its number: %q", seen.String())
	return ""
}

func newTerminalComputer(t *testing.T, scenario clitest.Scenario) *activation {
	t.Helper()
	a := newActivationWith(t, scenario, activationOptions{user: true, terminals: true})
	a.connect()
	return a
}

func (a *activation) switchTerminals(on bool) {
	a.t.Helper()
	if err := SetNodeTerminals(a.host.state.Root, on); err != nil {
		a.t.Fatal(err)
	}
}

func TestAShellIsDrivenThroughARealTunnelAndOffEndsIt(t *testing.T) {
	a := newTerminalComputer(t, clitest.Scenario{})
	list := fmt.Sprintf("/terminals?user=%d", a.node.UserID)
	if status, body := a.through("GET", list, ""); status != http.StatusOK || body != `{"on":false,"terminals":[]}`+"\n" {
		t.Fatalf("a computer nobody switched on: %d %s", status, body)
	}
	if status, body := a.through("POST", "/terminals", `{"user":1,"kind":"shell","folder":"home","cols":80,"rows":24}`); status != http.StatusForbidden || !strings.Contains(body, `"terminals_off"`) {
		t.Fatalf("an open with the switch off: %d %s", status, body)
	}
	a.switchTerminals(true)
	shell := a.openShell("home")
	pid := shell.pid()
	shell.typeIn("echo marker-$((40+2))\n")
	shell.until("marker-42")
	if status, body := a.through("GET", list, ""); status != http.StatusOK || !strings.Contains(body, shell.id) || !strings.Contains(body, `"on":true`) {
		t.Fatalf("the list: %d %s", status, body)
	}
	a.noStateFileHolds("marker-")
	a.switchTerminals(false)
	eventuallyWithin(t, 15*time.Second, "the shell to end", shellGone(t, pid))
	if status, body := a.through("GET", fmt.Sprintf("/terminals/%s/output?user=1&after=0", shell.id), ""); status != http.StatusForbidden {
		t.Fatalf("output with the switch off: %d %s", status, body)
	}
	a.switchTerminals(true)
	if _, refused := shell.read(); refused == nil || refused.Code != "ended" || refused.Reason != nodeterminals.EndedOff {
		t.Fatalf("the ended shell says %+v", refused)
	}
}

func (a *activation) noStateFileHolds(marker string) {
	a.t.Helper()
	looked := 0
	err := fs.WalkDir(a.host.state.Root.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil || !entry.Type().IsRegular() {
			return err
		}
		data, err := fs.ReadFile(a.host.state.Root.FS(), path)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		looked++
		if bytes.Contains(data, []byte(marker)) {
			a.t.Errorf("%s holds what was typed or shown", path)
		}
		return err
	})
	if err != nil || looked == 0 {
		a.t.Fatalf("%d files read: %v", looked, err)
	}
}

func TestARunawayShellBesideATurnStarvesNeither(t *testing.T) {
	a := newTerminalComputer(t, clitest.Scenario{MCP: []clitest.MCPCall{{Tool: "list_spaces"}}})
	a.switchTerminals(true)
	shell, quiet := a.openShell("home"), a.openShell("home")
	shell.typeIn("yes\n")
	stop, stopped := make(chan struct{}), make(chan struct{})
	total := 0
	go func() {
		defer close(stopped)
		for {
			select {
			case <-stop:
				return
			default:
			}
			data, refused := shell.read()
			if total += len(data); refused != nil {
				return
			}
		}
	}()
	res := awaitTurn(t, a.startTurn(t.Context(), a.conversation(), "t1", "hello"))
	if done := res.events[len(res.events)-1]; done.Type != cliworker.EventDone || done.Status != cliworker.StatusOK || !strings.Contains(done.Text, "mcp list_spaces: ok") {
		t.Fatalf("the turn beside a runaway shell: %d %s", res.code, res.body)
	}
	quiet.typeIn("echo calm-$((3+4))\n")
	quiet.until("calm-7")
	shell.typeIn("\x03")
	close(stop)
	<-stopped
	if total == 0 {
		t.Fatal("the runaway shell showed nothing")
	}
	shell.typeIn("echo back-$((4+4))\n")
	shell.until("back-8")
}

func TestRemovingTheComputerEndsItsShells(t *testing.T) {
	a := newTerminalComputer(t, clitest.Scenario{})
	a.switchTerminals(true)
	shell := a.openShell("home")
	pid := shell.pid()
	if err := a.s.Revoke(t.Context(), a.node.UserID, a.node.NodeID); err != nil {
		t.Fatal(err)
	}
	eventuallyWithin(t, 15*time.Second, "the shell to end", shellGone(t, pid))
}

func TestAShellGoesOnThroughADroppedTunnel(t *testing.T) {
	a := newTerminalComputer(t, clitest.Scenario{})
	a.switchTerminals(true)
	shell := a.openShell("home")
	shell.typeIn("kept=$((5+6))\n")
	dropTunnel(a)
	eventually(t, "the tunnel to be lost", func() bool { return !a.s.Online(a.node.NodeID) })
	eventuallyWithin(t, 30*time.Second, "the tunnel to come back", func() bool { return a.s.Online(a.node.NodeID) })
	shell.typeIn("echo still-$kept\n")
	shell.until("still-11")
}

func TestAShellStartsInASharedFolderByItsIdAndNeverInTheNodesState(t *testing.T) {
	a := newTerminalComputer(t, clitest.Scenario{})
	a.switchTerminals(true)
	work := filepath.Join(a.home, "work")
	if err := os.Mkdir(work, 0o700); err != nil {
		t.Fatal(err)
	}
	folder, err := AddNodeFolder(a.host.state.Root, a.host.state.Path, work, "Work", false)
	if err != nil {
		t.Fatal(err)
	}
	shell := a.openShell(folder.ID)
	shell.typeIn("echo at-$(pwd)-end\n")
	shell.until("at-" + folder.Path + "-end")
	if status, body := a.through("POST", "/terminals", `{"user":1,"kind":"shell","folder":"00000000000000aa","cols":80,"rows":24}`); status != http.StatusNotFound || !strings.Contains(body, "folder_gone") {
		t.Fatalf("a folder this computer does not share: %d %s", status, body)
	}
	if err := os.Remove(work); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(a.host.state.Path, work); err != nil {
		t.Fatal(err)
	}
	if status, body := a.through("POST", "/terminals", fmt.Sprintf(`{"user":1,"kind":"shell","folder":%q,"cols":80,"rows":24}`, folder.ID)); status != http.StatusNotFound || !strings.Contains(body, "folder_gone") {
		t.Fatalf("a folder that became a link to the node's state: %d %s", status, body)
	}
}

type framedNode struct {
	harness *gateHarness
	client  *http.ClientConn
	stop    func()
}

func serveTerminalsBehindFrames(t *testing.T, idle *IdleProbe) framedNode {
	t.Helper()
	state, _ := newUserHome(t)
	if err := adoptPairing(state.Root, testMark); err != nil {
		t.Fatal(err)
	}
	if err := SetNodeTerminals(state.Root, true); err != nil {
		t.Fatal(err)
	}
	gate, node := tcpPair(t)
	ended := make(chan error, 1)
	opts := NodeOptions{Account: testAccount, pairing: testMark, Terminals: testTerminals(t, state, realTempDir(t)), Idle: idle}
	go func() { ended <- opts.serve(t.Context(), node) }()
	stop := sync.OnceFunc(func() {
		_ = gate.Close()
		if err := <-ended; err != nil {
			t.Log("the node ended:", err)
		}
	})
	t.Cleanup(stop)
	harness := newGateHarness(t, gate)
	return framedNode{harness, h2Client(t, harness.tunnel(1)), stop}
}

func (n framedNode) do(t *testing.T, method, path, body string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, "http://node"+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(IdentityHeader, testAccount.Identity)
	resp, err := n.client.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(data)
}

func (n framedNode) open(t *testing.T) string {
	t.Helper()
	status, body := n.do(t, "POST", "/terminals", fmt.Sprintf(`{"user":%d,"kind":"shell","folder":"home","cols":80,"rows":24}`, testAccount.User))
	var opened nodeterminals.OpenReply
	if status != http.StatusOK || json.Unmarshal([]byte(body), &opened) != nil {
		t.Fatalf("open: %d %s", status, body)
	}
	return opened.ID
}

func TestANoGrantFrameEndsTheShellsAndTheTunnelGoesOn(t *testing.T) {
	n := serveTerminalsBehindFrames(t, nil)
	id := n.open(t)
	n.harness.send(frameStop, stopNoGrant, nil)
	eventuallyWithin(t, 15*time.Second, "the shell to end", func() bool {
		status, body := n.do(t, "POST", "/terminals/"+id+"/renew", fmt.Sprintf(`{"user":%d}`, testAccount.User))
		return status == http.StatusGone && strings.Contains(body, `"reason":"no_grant"`)
	})
	n.open(t)
}

func TestANodeThatStopsLeavesNoShell(t *testing.T) {
	n := serveTerminalsBehindFrames(t, nil)
	id := n.open(t)
	at := fmt.Sprintf("/terminals/%s/", id)
	if status, body := n.do(t, "POST", fmt.Sprintf("%sinput?user=%d&seq=1", at, testAccount.User), "echo pid-$$-end\n"); status != http.StatusOK {
		t.Fatalf("input: %d %s", status, body)
	}
	var pid string
	eventuallyWithin(t, 20*time.Second, "the shell to say its number", func() bool {
		_, body := n.do(t, "GET", fmt.Sprintf("%soutput?user=%d&after=0", at, testAccount.User), "")
		found := shownPID.FindStringSubmatch(body)
		if found != nil {
			pid = found[1]
		}
		return found != nil
	})
	gone := shellGone(t, pid)
	if gone() {
		t.Fatal("the shell is not running: this test proves nothing")
	}
	n.stop()
	if !gone() {
		t.Fatal("the node stopped and its shell goes on")
	}
}

func TestTheSwitchIsReadWithoutWaitingForWhoeverHoldsTheSettings(t *testing.T) {
	state := openState(t)
	unlock, err := lockNodeConfig(state)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	read := make(chan bool, 1)
	go func() {
		on, err := NodeTerminalsOn(state)
		read <- on || err != nil
	}()
	select {
	case wrong := <-read:
		if wrong {
			t.Fatal("a computer with no settings has terminals")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the switch waits for the settings' lock")
	}
}

func TestTheWorkerAPIRefusesAnotherIdentityBeforeTheTerminals(t *testing.T) {
	n := serveTerminalsBehindFrames(t, nil)
	req, err := http.NewRequestWithContext(t.Context(), "GET", fmt.Sprintf("http://node/terminals?user=%d", testAccount.User), nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(IdentityHeader, strings.Repeat("1", 32))
	resp, err := n.client.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode < 400 {
		t.Fatalf("another identity is answered: %d", resp.StatusCode)
	}
}

func TestAnUpdateIsHeldOffByAnOpenShell(t *testing.T) {
	idle := &IdleProbe{}
	n := serveTerminalsBehindFrames(t, idle)
	id := n.open(t)
	if _, ok := idle.Quiesce(); ok {
		t.Fatal("the node may restart under an open shell")
	}
	n.do(t, "POST", "/terminals/"+id+"/close", fmt.Sprintf(`{"user":%d}`, testAccount.User))
	release, ok := idle.Quiesce()
	if !ok {
		t.Fatal("an idle node is not idle")
	}
	release()
}

func TestANodeIsQuietOnlyWhenTurnsAndTerminalsAre(t *testing.T) {
	quiet, held := map[string]bool{"turns": true, "terminals": true}, map[string]int{}
	part := func(name string) func() (func(), bool) {
		return func() (func(), bool) {
			if !quiet[name] {
				return nil, false
			}
			held[name]++
			return func() { held[name]-- }, true
		}
	}
	idle := &IdleProbe{}
	idle.Set(part("turns"))
	idle.Add(part("terminals"))
	for _, busy := range []string{"turns", "terminals"} {
		quiet[busy] = false
		if _, ok := idle.Quiesce(); ok || held["turns"] != 0 || held["terminals"] != 0 {
			t.Fatalf("with busy %s: %v, still held %v", busy, ok, held)
		}
		quiet[busy] = true
	}
	release, ok := idle.Quiesce()
	if !ok || held["turns"] != 1 || held["terminals"] != 1 {
		t.Fatalf("%v %v", ok, held)
	}
	release()
	if held["turns"] != 0 || held["terminals"] != 0 {
		t.Fatalf("still held: %v", held)
	}
	only := &IdleProbe{}
	only.Add(part("terminals"))
	if _, ok := only.Quiesce(); !ok {
		t.Fatal("terminals alone are not asked")
	}
}

func TestTheNodeSweepsTheTerminalsOfAnEarlierRunWhenItStarts(t *testing.T) {
	state, _ := newUserHome(t)
	records := filepath.Join(state.Path, "terminals")
	if err := os.Mkdir(records, 0o700); err != nil {
		t.Fatal(err)
	}
	stale := filepath.Join(records, strings.Repeat("a", 32)+".json")
	if err := os.WriteFile(stale, []byte(`{"boot":"another"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	NodeTerminalsConfig{State: state}.Sweep()
	if _, err := os.Lstat(stale); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the record of an earlier run is still there: %v", err)
	}
}

func TestASweepThatFailsIsReportedAndStopsNoStart(t *testing.T) {
	state, _ := newUserHome(t)
	if err := os.WriteFile(filepath.Join(state.Path, "terminals"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	var said []string
	NodeTerminalsConfig{State: state, Report: func(message string) { said = append(said, message) }}.Sweep()
	if len(said) != 1 || strings.Contains(said[0], state.Path) {
		t.Fatalf("reported %q", said)
	}
}

func TestAShellGetsTheNodesOwnSearchPathAndLanguageOnly(t *testing.T) {
	t.Setenv("LANG", "pt_BR.UTF-8")
	t.Setenv("SECRET_OF_THE_NODE", "x")
	person := shellterm.Account{Name: "person", Home: "/home/person", Shell: "/bin/sh"}
	state, _ := newUserHome(t)
	got, err := NodeTerminalsConfig{State: state}.engineConfig(person)
	if err != nil {
		t.Fatal(err)
	}
	if got.Lang != "pt_BR.UTF-8" || got.Records != filepath.Join(state.Path, "terminals") || !strings.Contains(got.Path, "/usr/bin") || got.Account != person {
		t.Fatalf("%+v", got)
	}
	for _, bad := range []string{"", "a b", "x\ny", "../../etc", strings.Repeat("a", 65)} {
		if lang := shellLang(bad); lang != "C.UTF-8" {
			t.Errorf("LANG %q gives %q", bad, lang)
		}
	}
}

func TestTheTerminalSwitchIsStrictAndOffUnlessTurnedOn(t *testing.T) {
	if settings, err := parseNodeConfig([]byte(`{}`)); err != nil || settings.Terminals {
		t.Fatalf("%+v %v", settings, err)
	}
	for text, want := range map[string]bool{`{"terminal":{"on":true}}`: true, `{"terminal":{"on":false}}`: false} {
		if settings, err := parseNodeConfig([]byte(text)); err != nil || settings.Terminals != want {
			t.Errorf("%s: %+v %v", text, settings, err)
		}
	}
	for _, text := range []string{
		`{"terminal":true}`, `{"terminal":null}`, `{"terminal":{}}`, `{"terminal":{"on":"true"}}`, `{"terminal":{"on":1}}`, `{"terminal":{"on":null}}`,
		`{"terminal":{"on":true,"on":false}}`, `{"terminal":{"on":true,"root":true}}`, `{"terminal":{"on":true,"shell":"cmd"}}`, `{"terminal":{"On":true}}`, `{"terminals":{"on":true}}`,
		`{"terminal":{"on":true},"terminal":{"on":true}}`,
	} {
		if settings, err := parseNodeConfig([]byte(text)); err == nil || settings.Terminals {
			t.Errorf("%s is accepted: %+v", text, settings)
		}
	}
}

func TestTheSwitchLeavesTheOtherSettingsAloneAndOffLeavesNoTrace(t *testing.T) {
	state := openState(t)
	if err := ChangeNodeSetting(state, "cli.workdir", "/srv/work", false); err != nil {
		t.Fatal(err)
	}
	before, err := state.ReadFile("node.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := SetNodeTerminals(state, true); err != nil {
		t.Fatal(err)
	}
	on, err := state.ReadFile("node.json")
	if err != nil || !bytes.Contains(on, []byte(`"terminal"`)) {
		t.Fatalf("%s %v", on, err)
	}
	if err := SetNodeTerminals(state, false); err != nil {
		t.Fatal(err)
	}
	if after, err := state.ReadFile("node.json"); err != nil || !bytes.Equal(after, before) || bytes.Contains(after, []byte("terminal")) {
		t.Fatalf("a program from before terminals can't read\n%s\nwhich was\n%s\n%v", after, before, err)
	}
	if settings, err := LoadNodeSettings(state); err != nil || settings.Terminals || settings.CLI.WorkDir != "/srv/work" {
		t.Fatalf("%+v %v", settings, err)
	}
}

func TestAComputerWithNoFactoryOrAccountServesNoTerminals(t *testing.T) {
	built := 0
	factory := func(cliowner.Account, pairingMark) (*nodeterminals.Terminals, error) {
		built++
		return nil, errors.New("no")
	}
	if (NodeOptions{Account: testAccount}).startTerminals() != nil || (NodeOptions{Terminals: factory}).startTerminals() != nil || built != 0 {
		t.Fatalf("terminals were built %d times", built)
	}
	if (NodeOptions{Account: testAccount, Terminals: factory}).startTerminals() != nil || built != 1 {
		t.Fatal("a computer whose terminals can't start does not go on without them")
	}
}

func TestTheDoctorSaysWhetherTerminalsAreOn(t *testing.T) {
	for want, answer := range map[string]func() (bool, error){
		"terminals are off": func() (bool, error) { return false, nil },
		"terminals are on":  func() (bool, error) { return true, nil },
		"failed terminal":   func() (bool, error) { return false, errNodeTerminal },
	} {
		eachKit(t, func(t *testing.T, f *serviceFixture, kit serviceKit) {
			h := newDoctor(t, f, kit)
			h.terminal = answer
			var out bytes.Buffer
			err := userDoctorOn(h, "", false, &out)
			if !strings.Contains(out.String(), want) || (err != nil) != strings.HasPrefix(want, "failed") {
				t.Errorf("want %q, got %v:\n%s", want, err, out.String())
			}
		})
	}
}

func hearOutput(t *testing.T, r *terminalRig, ws *websocket.Conn, want string) int64 {
	t.Helper()
	var seen []byte
	for {
		var e deskterm.Event
		if err := websocket.JSON.Receive(ws, &e); err != nil {
			t.Fatalf("waiting for %q after %q: %v", want, seen, err)
		}
		if e.Type != "output" {
			t.Fatalf("waiting for %q after %q: %+v", want, seen, e)
		}
		seen = append(seen, e.Data...)
		if bytes.Contains(seen, []byte(want)) {
			return e.Start + int64(len(e.Data))
		}
	}
}

func TestThePersonsPageDrivesARealShellOnTheComputer(t *testing.T) {
	a := newTerminalComputer(t, clitest.Scenario{})
	waits := usualTerminalWaits
	waits.renew, waits.retry = 50*time.Millisecond, 20*time.Millisecond
	a.s.enableTerminals(true, waits, deskterm.Options{Every: 20 * time.Millisecond, CloseWait: 10 * time.Second})
	r := &terminalRig{fixture: a.fixture, node: a.node.NodeID, server: a.srv}
	r.turn(true)
	r.refused(laptopLogin, testPassword, http.StatusConflict, "node_terminal_computer_off")
	a.switchTerminals(true)
	if got := r.listed(laptopLogin).Computer; got != ComputerTerminalOn {
		t.Fatalf("the server reads the computer's switch as %q", got)
	}

	id := r.open(laptopLogin, testPassword)
	ws := r.attach(laptopLogin, id, 0)
	r.hear(ws, "ready")
	r.say(ws, map[string]any{"op": "input", "data": "echo marker-$((40+2))\r"})
	hearOutput(t, r, ws, "marker-42")
	r.say(ws, map[string]any{"op": "resize", "cols": 101, "rows": 33})
	r.say(ws, map[string]any{"op": "input", "data": "until [ \"$(stty size)\" = '33 101' ]; do sleep 0.1; done; echo sized-$((1+1))\r"})
	after := hearOutput(t, r, ws, "sized-2")
	_ = ws.Close()

	ws = r.attach(laptopLogin, id, after)
	r.hear(ws, "ready")
	r.say(ws, map[string]any{"op": "input", "data": "echo back-$((1+2)); exit\r"})
	hearOutput(t, r, ws, "back-3")
	r.endedAs("exited")

	r.open(laptopLogin, "")
	a.switchTerminals(false)
	r.endedAs("off")
	a.switchTerminals(true)
	last := r.open(laptopLogin, "")
	if w := r.as(laptopLogin, "DELETE", r.path("/"+last), ""); w.Code != http.StatusNoContent {
		t.Fatalf("ending it: %d %s", w.Code, w.Body)
	}
	r.endedAs("closed")
	if status, body := a.through("GET", fmt.Sprintf("/terminals?user=%d", a.node.UserID), ""); status != http.StatusOK || body != `{"on":true,"terminals":[]}`+"\n" {
		t.Fatalf("the computer still lists a shell: %d %s", status, body)
	}
}
