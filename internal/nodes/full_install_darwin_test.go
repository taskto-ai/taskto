package nodes

import (
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

const (
	fullInstallEnv     = "TASKTO_MACOS_E2E"
	fullInstallPerson  = "TASKTO_E2E_PERSON"
	fullInstallProgram = "TASKTO_E2E_PROGRAM"
	fullInstallPlain   = "TASKTO_E2E_PLAIN_PROGRAM"
	fullInstallWait    = 120 * time.Second
	sipRefusal         = "system integrity protection must be on"
	ptyRunner          = `import os, pty, sys
sys.exit(os.waitstatus_to_exitcode(pty.spawn(sys.argv[1:])))`
)

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestFullInstall(t *testing.T) {
	if os.Getenv(fullInstallEnv) != "1" {
		t.Skip("the macOS full-install job sets TASKTO_MACOS_E2E=1 and runs this as root through macos-without-sudo.sh")
	}
	if os.Geteuid() != 0 {
		t.Fatal("this runs as root, which is what sudo taskto node install is, for the account in " + fullInstallPerson)
	}
	program := fullInstallPath(t, fullInstallProgram)
	plain := fullInstallPath(t, fullInstallPlain)
	person, err := user.Lookup(os.Getenv(fullInstallPerson))
	if err != nil {
		t.Fatal(err)
	}
	t.Run("the person cannot run sudo without a password", func(t *testing.T) {
		out, err := exec.Command("sudo", "-n", "-u", person.Username, "/usr/bin/sudo", "-n", "true").CombinedOutput()
		if err == nil {
			t.Fatalf("%s runs sudo without a password, which the node refuses to start for:\n%s", person.Username, out)
		}
		listing, _ := exec.Command("sudo", "-n", "-u", person.Username, "/usr/bin/sudo", "-n", "-l").Output()
		if strings.Contains(string(listing), "NOPASSWD") {
			t.Fatalf("%s's sudo rules list NOPASSWD:\n%s", person.Username, listing)
		}
	})
	t.Run("a Mac with System Integrity Protection off is refused", func(t *testing.T) {
		reply, _ := exec.Command(csrutilPath, "status").Output()
		if string(reply) == sipEnabledReply {
			t.Skip("this Mac has System Integrity Protection on, so there is nothing to refuse")
		}
		out, err := fullInstallRoot(plain, "node", "install", "--user", person.Username)
		if err == nil || !strings.Contains(strings.ToLower(out), sipRefusal) {
			t.Fatalf("an install on a Mac with SIP off: %v\n%s", err, out)
		}
		if _, err := os.Stat("/Library/LaunchDaemons/" + daemonLabel + ".plist"); !os.IsNotExist(err) {
			t.Fatalf("the refused install left its daemon plist: %v", err)
		}
	})
	for i, round := range []string{"the first install", "the same install again after an uninstall"} {
		t.Run(round, func(t *testing.T) { fullInstallRound(t, program, person, fmt.Sprintf("r%d", i+1)) })
	}
}

func fullInstallNodeState(home string) string {
	return filepath.Join(home, "Library", "Application Support", "taskto")
}

func fullInstallClaimNodeState(home string) (func(), error) {
	state := fullInstallNodeState(home)
	_, err := os.Lstat(state)
	if err == nil {
		return nil, fmt.Errorf("%s is already there, and this test will not use or remove a node state it did not make", state)
	}
	if !os.IsNotExist(err) {
		return nil, fmt.Errorf("could not look at %s: %w", state, err)
	}
	return func() { _ = os.RemoveAll(state) }, nil
}

func fullInstallPath(t *testing.T, name string) string {
	t.Helper()
	path := os.Getenv(name)
	if !filepath.IsAbs(path) {
		t.Fatalf("%s is not an absolute path: %q", name, path)
	}
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		t.Fatalf("%s names no program: %v", name, err)
	}
	return path
}

func fullInstallRoot(program string, args ...string) (string, error) {
	python, err := exec.LookPath("python3")
	if err != nil {
		return "", err
	}
	command := append([]string{"-I", "-c", ptyRunner, program}, args...)
	out, err := exec.Command(python, command...).CombinedOutput()
	return string(out), err
}

func fullInstallFakeCLIs(t *testing.T, person *user.User, uid, gid int) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(person.HomeDir, ".local", "bin")
	var missing []string
	for d := dir; d != person.HomeDir; d = filepath.Dir(d) {
		if _, err := os.Lstat(d); err == nil {
			break
		}
		missing = append(missing, d)
	}
	for i := len(missing) - 1; i >= 0; i-- {
		if err := os.Mkdir(missing[i], 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chown(missing[i], uid, gid); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Remove(missing[i]) })
	}
	for _, name := range []string{"claude", "codex", "grok"} {
		path := filepath.Join(dir, name)
		if _, err := os.Lstat(path); err == nil {
			t.Fatalf("%s is already there, and this test will not replace a program of the person's", path)
		}
		if err := os.WriteFile(path, data, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chown(path, uid, gid); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Remove(path) })
	}
}

func fullInstallRound(t *testing.T, program string, person *user.User, round string) {
	removeState, err := fullInstallClaimNodeState(person.HomeDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(removeState)
	e := newTunnelEnv(t, envOptions{unpaired: true})
	e.s.now = time.Now
	a := &activation{tunnelEnv: e, t: t, ended: make(chan error, 1)}
	a.wireServer()
	parsed, err := strconv.ParseUint(person.Uid, 10, 32)
	if err != nil {
		t.Fatal(err)
	}
	uid := uint32(parsed & math.MaxUint32)
	group, err := strconv.ParseUint(person.Gid, 10, 32)
	if err != nil {
		t.Fatal(err)
	}
	fullInstallFakeCLIs(t, person, int(uid), int(group&math.MaxUint32))
	t.Cleanup(func() { _, _ = fullInstallRoot(program, "node", "uninstall") })

	if out, err := fullInstallRoot(program, "node", "install", "--user", person.Username); err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	if out, err := fullInstallRoot(program, "node", "install", "--user", person.Username); err == nil {
		t.Fatalf("a second install of an installed node succeeded:\n%s", out)
	}

	fullInstallNodePID(t, uid)
	var paired lockedBuffer
	pairEnded := make(chan error, 1)
	var pairOver atomic.Bool
	var running sync.Mutex
	var current *exec.Cmd
	stopped := false
	t.Cleanup(func() {
		running.Lock()
		defer running.Unlock()
		stopped = true
		if current != nil && !pairOver.Load() {
			_ = current.Process.Kill()
		}
	})
	code := e.code(1)
	go func() {
		for {
			pair := exec.Command(program, "node", "pair", "--server", e.srv.URL, "--code", code, "--name", "ci-mac")
			var attempt lockedBuffer
			pair.Stdout, pair.Stderr = &attempt, &attempt
			running.Lock()
			if stopped {
				running.Unlock()
				return
			}
			err := pair.Start()
			current = pair
			running.Unlock()
			if err == nil {
				err = pair.Wait()
			}
			_, _ = paired.Write([]byte(attempt.String()))
			if err != nil && strings.Contains(attempt.String(), "the node is not running") {
				time.Sleep(time.Second)
				continue
			}
			pairOver.Store(true)
			pairEnded <- err
			return
		}
	}()

	var node PairedNode
	pairDeadline := time.Now().Add(fullInstallWait)
	for e.s.db.QueryRow(`SELECT id, user_id, identity FROM nodes ORDER BY id DESC LIMIT 1`).Scan(&node.NodeID, &node.UserID, &node.Identity) != nil {
		if pairOver.Load() || time.Now().After(pairDeadline) {
			logged, _ := os.ReadFile("/Library/Logs/taskto-node.log")
			t.Fatalf("the pairing did not reach the server (pair command ended: %v)\npair output:\n%s\nnode log:\n%s", pairOver.Load(), paired.String(), logged)
		}
		time.Sleep(50 * time.Millisecond)
	}
	confirm := e.request("POST", fmt.Sprintf("/api/me/nodes/%d/confirm", node.NodeID), fmt.Sprintf(`{"password":%q,"workspaces":%s}`, testPassword, ids([]int64{1})), 1, owner)
	if confirm.Code != 204 {
		t.Fatalf("confirm: %d %s\n%s", confirm.Code, confirm.Body, paired.String())
	}
	select {
	case err := <-pairEnded:
		if err != nil {
			t.Fatalf("pair: %v\n%s", err, paired.String())
		}
	case <-time.After(fullInstallWait):
		t.Fatalf("pair did not end:\n%s", paired.String())
	}

	eventuallyWithin(t, fullInstallWait, "the real gate to connect the real node's tunnel", func() bool { return e.s.Online(node.NodeID) })
	a.node = node
	a.account = cliowner.Account{User: node.UserID, Identity: node.Identity}
	a.addCLIAccount()
	conversation := a.conversation()
	fullInstallTurn(t, a, node, person, int(uid), conversation, round+"-t1")

	before := fullInstallNodePID(t, uid)
	oldTunnel := e.s.reg.Current(node.NodeID)
	if oldTunnel == nil {
		t.Fatal("the gate's tunnel has no reservation to compare the restarted node's with")
	}
	if err := syscall.Kill(before, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	eventuallyWithin(t, fullInstallWait, "the supervisor to start the node again and a new tunnel reservation to take its place", func() bool {
		after, err := fullInstallJobPID(uid)
		return err == nil && fullInstallRestarted(oldTunnel, e.s.reg.Current(node.NodeID), before, after) && e.s.Online(node.NodeID)
	})
	fullInstallTurn(t, a, node, person, int(uid), conversation, round+"-t2")

	if out, err := fullInstallRoot(program, "node", "doctor"); err != nil {
		t.Fatalf("doctor: %v\n%s", err, out)
	}
	if out, err := fullInstallRoot(program, "node", "uninstall"); err != nil {
		t.Fatalf("uninstall: %v\n%s", err, out)
	}
	for _, path := range []string{"/Library/LaunchDaemons/" + daemonLabel + ".plist", "/Library/Application Support/taskto/node/install.json"} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Errorf("%s is still there after the uninstall: %v", path, err)
		}
	}
	if err := exec.Command("dscl", ".", "-read", "/Users/"+witnessGateAccount).Run(); err == nil {
		t.Errorf("the gate's account is still there after the uninstall")
	}
	eventuallyWithin(t, fullInstallWait, "the uninstalled node's tunnel to close", func() bool { return !e.s.Online(node.NodeID) })
	if out, err := fullInstallRoot(program, "node", "uninstall"); err != nil {
		t.Fatalf("a second uninstall: %v\n%s", err, out)
	}
}

func fullInstallTurn(t *testing.T, a *activation, node PairedNode, person *user.User, uid int, conversation int64, turn string) {
	t.Helper()
	mustExec(t, a.s.db, `UPDATE cli_accounts SET state = 'connected' WHERE user_id = ? AND node_id = ?`, node.UserID, node.NodeID)
	prompt := "hello from " + turn
	res := awaitTurn(t, a.startTurn(t.Context(), conversation, turn, prompt))
	if res.code != 200 {
		t.Fatalf("the turn answered %d:\n%s", res.code, res.body)
	}
	var ran int
	if err := a.s.db.QueryRow(`SELECT count(*) FROM node_turns WHERE node_id = ? AND turn_id = ?`, node.NodeID, fmt.Sprintf("c%d-%s", conversation, turn)).Scan(&ran); err != nil || ran != 1 {
		t.Fatalf("the server's record of the turn: %d %v", ran, err)
	}
	var calls []clitest.Call
	for _, dir := range fullInstallCallDirs(t, person.HomeDir) {
		calls = append(calls, clitest.Calls(t, dir)...)
	}
	for _, problem := range fullInstallTurnProblems(res.events, calls, prompt, uid, person.HomeDir) {
		t.Error(problem + "\n" + res.body)
	}
}

func fullInstallTurnProblems(events []cliworker.Event, calls []clitest.Call, prompt string, uid int, home string) []string {
	var problems []string
	if loginRequiredIndex(events) < 0 {
		problems = append(problems, "the signed-out CLI's turn did not end in a login-required event")
	}
	var mine []clitest.Call
	for _, call := range calls {
		if strings.Contains(call.Prompt, prompt) {
			mine = append(mine, call)
		}
	}
	var ran []clitest.Call
	for _, call := range mine {
		if !call.SessionMissing {
			ran = append(ran, call)
		}
	}
	if len(ran) != 1 {
		return append(problems, fmt.Sprintf("the fake CLI recorded %d calls with the prompt %q that found their session, want 1", len(ran), prompt))
	}
	for _, call := range mine {
		if call.UID != uid {
			problems = append(problems, fmt.Sprintf("the turn ran as uid %d, want the person's %d", call.UID, uid))
		}
		if !withinDirectory(home, call.Dir) {
			problems = append(problems, fmt.Sprintf("the turn ran in %s, which is not in the person's home %s", call.Dir, home))
		}
	}
	return problems
}

func withinDirectory(root, path string) bool {
	if real, err := filepath.EvalSymlinks(root); err == nil {
		root = real
	}
	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	rel, err := filepath.Rel(root, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func fullInstallRestarted(old, current *Reservation, before, after int) bool {
	return current != nil && current != old && after > 0 && after != before
}

func loginRequiredIndex(events []cliworker.Event) int {
	for i, event := range events {
		if event.Type == cliworker.EventLoginRequired {
			return i
		}
	}
	return -1
}

func fullInstallCallDirs(t *testing.T, home string) []string {
	t.Helper()
	var dirs []string
	root := filepath.Join(home, "Library", "Application Support", "taskto")
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.Type().IsRegular() && entry.Name() == "calls.jsonl" {
			dirs = append(dirs, filepath.Dir(path))
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return dirs
}

func fullInstallJobPID(uid uint32) (int, error) {
	out, err := runLaunchctl("print", sessionDomain(uid)+"/"+daemonLabel+sessionLabelSuffix)
	if err != nil {
		return 0, err
	}
	found := nodeJobPIDLine.FindStringSubmatch(out)
	if found == nil {
		return 0, io.ErrUnexpectedEOF
	}
	return strconv.Atoi(found[1])
}

func fullInstallNodePID(t *testing.T, uid uint32) int {
	t.Helper()
	var pid int
	eventuallyWithin(t, fullInstallWait, "the node's job to run in the person's session", func() bool {
		var err error
		pid, err = fullInstallJobPID(uid)
		return err == nil && pid > 0
	})
	return pid
}
