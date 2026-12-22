package cliworker_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

func terminalOwner(user int64) cliworker.TerminalOwner {
	return cliworker.TerminalOwner{Account: acct(user), Login: cliworker.IdentityForTest(123)}
}

var terminalSize = cliworker.TerminalSize{Cols: 90, Rows: 30}

func terminalWorker(t *testing.T, idle time.Duration) *isoHarness {
	t.Helper()
	return newIsolatedWith(t, func(cfg *cliworker.Config, _ string) { cfg.EnableTerminalForTest(idle) })
}

func openTerminal(t *testing.T, h *isoHarness, user int64) *cliworker.Terminal {
	t.Helper()
	term, err := h.w.OpenTerminal(t.Context(), terminalOwner(user), terminalSize)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(term.Close)
	return term
}

func sendTerminal(t *testing.T, term *cliworker.Terminal, input string) {
	t.Helper()
	if err := term.Input([]byte(input)); err != nil {
		t.Fatal(err)
	}
}

func terminalUntil(t *testing.T, term *cliworker.Terminal, pos *int64, want string) string {
	t.Helper()
	start := *pos
	out, err := readTerminalUntil(t.Context(), term, pos, want)
	if err != nil {
		t.Fatalf("read at %d: %v, waiting for %q in %q", start, err, want, out)
	}
	return out
}

func readTerminalUntil(parent context.Context, term *cliworker.Terminal, pos *int64, want string) (string, error) {
	ctx, cancel := context.WithTimeout(parent, 5*time.Second)
	defer cancel()
	var out strings.Builder
	for !strings.Contains(out.String(), want) {
		start, data, err := term.Read(ctx, *pos)
		if err != nil {
			return out.String(), fmt.Errorf("got %d, %w", start, err)
		}
		if start != *pos {
			return out.String(), fmt.Errorf("got %d", start)
		}
		*pos += int64(len(data))
		out.Write(data)
	}
	return out.String(), nil
}

func waitTerminal(t *testing.T, term *cliworker.Terminal) {
	t.Helper()
	select {
	case <-term.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("terminal did not stop")
	}
}

func TestIsolationTerminalLoginAndReattach(t *testing.T) {
	t.Setenv("WORKER_PRIVATE", "never-in-shell")
	h := terminalWorker(t, time.Minute)
	term := openTerminal(t, h, 1)
	var pos int64
	sendTerminal(t, term, "printf 'identity:%s:%s:%s:%s:%s:%s\\n' \"$(id -u)\" \"$(id -g)\" \"$PWD\" \"$HOME\" \"$TERM\" \"${WORKER_PRIVATE-unset}\"; printf 'shell=%d!\\n' $$; shopt -q login_shell && echo login-ok; stty size\n")
	uid := h.uid(1) + cliworker.FirstHomeForTest
	out := terminalUntil(t, term, &pos, "30 90\r\n")
	for _, want := range []string{fmt.Sprintf("identity:%d:%d:%s/.terminal-", uid, uid, h.layout.Root), ":xterm-256color:unset", "\r\nlogin-ok\r\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %q", want, out)
		}
	}
	pid := regexp.MustCompile(`shell=([0-9]+)!`).FindStringSubmatch(out)
	if pid == nil {
		t.Fatal(out)
	}
	status, err := os.ReadFile("/proc/" + pid[1] + "/status")
	if err != nil || !bytes.Contains(status, []byte("NoNewPrivs:\t1")) {
		t.Fatalf("missing no_new_privs: %v", err)
	}
	wrongLogin := terminalOwner(1)
	wrongLogin.Login = cliworker.IdentityForTest(4)
	reused := terminalOwner(1)
	reused.Account.Identity = terminalOwner(2).Account.Identity
	for _, owner := range []cliworker.TerminalOwner{terminalOwner(2), wrongLogin, reused} {
		if _, ok := h.w.TerminalOf(owner, term.ID()); ok {
			t.Fatalf("another login could attach: %+v", owner)
		}
	}
	resized := cliworker.TerminalSize{Rows: 44, Cols: 120}
	if err := term.Resize(resized); err != nil {
		t.Fatal(err)
	}
	sendTerminal(t, term, "PS1='rea''dy> '\n")
	terminalUntil(t, term, &pos, "ready> ")
	afterResize, sizeErr := cliworker.MasterSizeForTest(term)
	if sizeErr != nil || afterResize != resized {
		t.Fatalf("asked for %+v, the terminal reports %+v at the next prompt (%v)", resized, afterResize, sizeErr)
	}
	sendTerminal(t, term, "sh -c 'stty size; exec sleep 60'\n")
	attached, ok := h.w.TerminalOf(terminalOwner(1), term.ID())
	if !ok {
		t.Fatal("lost terminal")
	}
	start := pos
	tail, err := readTerminalUntil(t.Context(), attached, &pos, "44 120\r\n")
	if err != nil {
		atFailure, sizeErr := cliworker.MasterSizeForTest(attached)
		t.Fatalf("read at %d: %v, waiting for the shell to report %+v: Resize was asked for %+v, the terminal reported %+v at the next prompt and %+v (%v) now, output since the resize %q",
			start, err, resized, resized, afterResize, atFailure, sizeErr, tail)
	}
	sendTerminal(t, attached, "\x03")
	terminalUntil(t, attached, &pos, "ready> ")
	sendTerminal(t, attached, "printf 'resumed-%s\\n' yes\n")
	terminalUntil(t, attached, &pos, "resumed-yes")
	sendTerminal(t, attached, "exit\n")
	waitTerminal(t, term)
	if _, ok := h.w.TerminalOf(terminalOwner(1), term.ID()); ok {
		t.Fatal("exited terminal still available")
	}
}

func TestIsolationTerminalExitRunsCleanupAndKeepsServing(t *testing.T) {
	var failed atomic.Bool
	h := newIsolatedWith(t, func(cfg *cliworker.Config, _ string) {
		cfg.EnableTerminalForTest(time.Minute)
		cfg.TerminalFailureForTest(func() { failed.Store(true) })
	})
	a, b := openTerminal(t, h, 1), openTerminal(t, h, 2)
	var pos int64
	sendTerminal(t, a, "(trap '' HUP; exec sleep 300) & printf 'started-%s\\n' job; exit\n")
	terminalUntil(t, a, &pos, "started-job")
	waitTerminal(t, a)
	if failed.Load() {
		t.Fatal("the cleanup after a normal exit failed")
	}
	pos = 0
	sendTerminal(t, b, "printf 'still-%s\\n' alive\n")
	terminalUntil(t, b, &pos, "still-alive")
	c := openTerminal(t, h, 1)
	pos = 0
	sendTerminal(t, c, "printf 'again-%s\\n' ok\n")
	terminalUntil(t, c, &pos, "again-ok")
	if failed.Load() {
		t.Fatal("the worker stopped serving")
	}
}

func TestIsolationTerminalCloseReapsOnlyItsJobs(t *testing.T) {
	h := terminalWorker(t, time.Minute)
	a, b := openTerminal(t, h, 1), openTerminal(t, h, 1)
	var pos int64
	sendTerminal(t, a, "(trap '' HUP; printf 'pids:%d:%d!\\n' $$ $BASHPID; exec sleep 300) & wait\n")
	out := terminalUntil(t, a, &pos, "!\r\n")
	match := regexp.MustCompile(`pids:([0-9]+):([0-9]+)!`).FindStringSubmatch(out)
	if match == nil {
		t.Fatalf("no job in %q", out)
	}
	a.Close()
	for _, raw := range match[1:] {
		pid, _ := strconv.Atoi(raw)
		if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
			t.Errorf("pid %d after close: %v", pid, err)
		}
	}
	if err := a.Input([]byte("x")); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal(err)
	}
	if err := a.Resize(terminalSize); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal(err)
	}
	pos = 0
	sendTerminal(t, b, "printf 'still-%s\\n' alive\n")
	terminalUntil(t, b, &pos, "still-alive")
}

func TestIsolationTerminalLifetimeAndRemoval(t *testing.T) {
	h := terminalWorker(t, time.Minute)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a, err := h.w.OpenTerminal(ctx, terminalOwner(1), terminalSize)
	if err != nil {
		t.Fatal(err)
	}
	b := openTerminal(t, h, 2)
	cancel()
	waitTerminal(t, a)
	c := openTerminal(t, h, 1)
	if err := h.w.Forget(t.Context(), acct(1)); err != nil {
		t.Fatal(err)
	}
	waitTerminal(t, c)
	if _, err := h.w.OpenTerminal(t.Context(), terminalOwner(1), terminalSize); !errors.Is(err, cliworker.ErrForgotten) {
		t.Fatal(err)
	}
	if _, ok := h.w.TerminalOf(terminalOwner(2), b.ID()); !ok {
		t.Fatal("other account stopped")
	}
	h.w.Close()
	waitTerminal(t, b)
	if _, err := h.w.OpenTerminal(t.Context(), terminalOwner(2), terminalSize); !errors.Is(err, cliworker.ErrClosed) {
		t.Fatal(err)
	}
}

func TestIsolationTerminalIdleDespiteOutput(t *testing.T) {
	h := terminalWorker(t, 500*time.Millisecond)
	term := openTerminal(t, h, 1)
	sendTerminal(t, term, "while true; do echo tick; sleep .05; done\n")
	var pos int64
	terminalUntil(t, term, &pos, "\r\ntick\r\n")
	waitTerminal(t, term)
}

func TestIsolationTerminalLimit(t *testing.T) {
	h := terminalWorker(t, time.Minute)
	one := openTerminal(t, h, 1)
	for range 7 {
		openTerminal(t, h, 1)
	}
	owner := terminalOwner(1)
	owner.Login = cliworker.IdentityForTest(456)
	if _, err := h.w.OpenTerminal(t.Context(), owner, terminalSize); !errors.Is(err, cliworker.ErrTerminalLimit) {
		t.Fatal(err)
	}
	openTerminal(t, h, 2)
	one.Close()
	openTerminal(t, h, 1)
}

func TestIsolationTerminalDisabledAndInvalid(t *testing.T) {
	h := newIsolated(t)
	if _, err := h.w.OpenTerminal(t.Context(), terminalOwner(1), terminalSize); !errors.Is(err, cliworker.ErrTerminalDisabled) {
		t.Fatal(err)
	}
	h = terminalWorker(t, time.Minute)
	owner := terminalOwner(1)
	owner.Login = ""
	if _, err := h.w.OpenTerminal(t.Context(), owner, terminalSize); err == nil {
		t.Fatal("missing login")
	}
	for _, size := range []cliworker.TerminalSize{{}, {Rows: 1, Cols: 1001}, {Rows: 1001, Cols: 1}} {
		if _, err := h.w.OpenTerminal(t.Context(), terminalOwner(1), size); !errors.Is(err, cliworker.ErrTerminalSize) {
			t.Fatal(err)
		}
	}
	if h.w.HelperLaunchesForTest() != 0 {
		t.Fatal("helper launched")
	}
	term := openTerminal(t, h, 1)
	if err := term.Resize(cliworker.TerminalSize{}); !errors.Is(err, cliworker.ErrTerminalSize) {
		t.Fatal(err)
	}
	if err := term.Input(make([]byte, 32769)); err == nil {
		t.Fatal("oversized input")
	}
	if err := term.Input(nil); err == nil {
		t.Fatal("empty input")
	}
}

func TestIsolationTerminalFailedStartReleasesSlot(t *testing.T) {
	var missing string
	h := newIsolatedWith(t, func(cfg *cliworker.Config, base string) {
		cfg.EnableTerminalForTest(time.Minute)
		missing = base + "/missing"
		cfg.Helper = missing
	})
	for range 10 {
		_, err := h.w.OpenTerminal(t.Context(), terminalOwner(1), terminalSize)
		if !errors.Is(err, syscall.ENOENT) {
			t.Fatal(err)
		}
	}
	copyFile(t, missing)
	if err := h.w.Forget(t.Context(), acct(1)); err != nil {
		t.Fatal(err)
	}
}

func TestIsolationTerminalCloseUnblocksInput(t *testing.T) {
	h := terminalWorker(t, time.Minute)
	term := openTerminal(t, h, 1)
	sendTerminal(t, term, "stty raw -echo; printf 'not-%s' reading; exec sleep 60\n")
	var pos int64
	terminalUntil(t, term, &pos, "not-reading")
	result := make(chan error, 1)
	go func() { result <- term.Input(make([]byte, 32768)) }()
	select {
	case err := <-result:
		t.Fatalf("write should have blocked, got %v", err)
	case <-time.After(100 * time.Millisecond):
	}
	term.Close()
	select {
	case err := <-result:
		if err == nil {
			t.Fatal("write unexpectedly succeeded")
		}
	case <-time.After(time.Second):
		t.Fatal("write remained blocked")
	}
}

func TestIsolationTerminalStaleHandle(t *testing.T) {
	h := terminalWorker(t, time.Minute)
	term := openTerminal(t, h, 1)
	var pos int64
	sendTerminal(t, term, "printf 'before-%s\\n' restart\n")
	terminalUntil(t, term, &pos, "before-restart")
	owner := terminalOwner(1)
	next := owner
	next.Account.Boot = cliworker.IdentityForTest(998)
	if err := h.w.Reconcile(t.Context(), bootCensus(next.Account.Boot, time.Now(), map[int64]string{1: owner.Account.Identity})); err != nil {
		t.Fatal(err)
	}
	waitTerminal(t, term)
	if _, _, err := term.Read(t.Context(), 0); !errors.Is(err, cliworker.ErrTerminalEnded) {
		t.Fatalf("stale output: %v", err)
	}
	if _, err := h.w.OpenTerminal(t.Context(), owner, terminalSize); !errors.Is(err, cliworker.ErrStaleBoot) {
		t.Fatal(err)
	}
	for _, a := range []cliworker.TerminalOwner{owner, next} {
		if _, ok := h.w.TerminalOf(a, term.ID()); ok {
			t.Fatal("old handle survived server restart")
		}
	}
	second, err := h.w.OpenTerminal(t.Context(), next, terminalSize)
	if err != nil {
		t.Fatal(err)
	}
	h.w.Close()
	w, err := cliworker.New(h.cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if _, ok := w.TerminalOf(next, second.ID()); ok {
		t.Fatal("old handle survived worker restart")
	}
}

func TestIsolationTerminalAndSameAccountsTurn(t *testing.T) {
	h := terminalWorker(t, time.Minute)
	h.signIn(t, 1, cliworker.Claude)
	agent := h.home(1)
	asAgent := func(script string, data []byte) {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "/bin/sh", "-ec", script, "sh", agent.Home, agent.Config(cliworker.Claude))
		cmd.Dir = "/"
		cmd.Env = []string{"PATH=/usr/bin:/bin"}
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: h.credential(t, 1)}
		cmd.Stdin = bytes.NewReader(data)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v %s", err, out)
		}
	}
	asAgent(`echo 'echo planted-startup' > "$1/.bash_profile"; test -r "$2/.credentials.json"`, nil)
	term := openTerminal(t, h, 1)
	var pos int64
	sendTerminal(t, term, fmt.Sprintf(`test ! -r '%s/.credentials.json' && test -z "$CLAUDE_CONFIG_DIR$CODEX_HOME$GROK_HOME" && echo private > "$HOME/credential" && printf 'separate:%%d:%%s:%%s!\n' "$$" "$(tty)" "$HOME"`+"\n", agent.Config(cliworker.Claude)))
	out := terminalUntil(t, term, &pos, "!\r\n")
	match := regexp.MustCompile(`separate:([0-9]+):(/dev/pts/[0-9]+):(/[^!]+)!`).FindStringSubmatch(out)
	if match == nil || strings.Contains(out, "planted-startup") {
		t.Fatalf("shell startup or credential isolation failed: %q", out)
	}
	pid, pty, home := match[1], match[2], match[3]
	probes := []string{"read:" + home + "/credential", "write:" + home + "/.bash_profile", "write:" + pty, "write:/proc/" + pid + "/fd/0", "kill:" + pid}
	data, err := json.Marshal(clitest.Scenario{Probes: probes})
	if err != nil {
		t.Fatal(err)
	}
	asAgent(`cat > "$2/scenario.json"`, data)
	done := last(run(t, h.w, spec("terminal-boundary", 1, cliworker.Claude, "probe")))
	if done.Status != cliworker.StatusOK {
		t.Fatal(done.Status)
	}
	for _, p := range probes {
		got := probeResult(done.Text, p)
		if !strings.Contains(got, "permission denied") && !strings.Contains(got, "operation not permitted") {
			t.Errorf("turn's %s: %s", p, got)
		}
	}
	sendTerminal(t, term, "printf 'after-%s\\n' turn\n")
	terminalUntil(t, term, &pos, "after-turn")
	term.Close()
	if _, err := os.Lstat(home); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("terminal home retained: %v", err)
	}
}

func TestIsolationTerminalHelperLossAcrossLogins(t *testing.T) {
	h := terminalWorker(t, time.Minute)
	a := openTerminal(t, h, 1)
	owner := terminalOwner(1)
	owner.Login = cliworker.IdentityForTest(456)
	b, err := h.w.OpenTerminal(t.Context(), owner, terminalSize)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	var pos int64
	sendTerminal(t, a, "echo secret > private; chmod 755 .; chmod 644 private; (trap '' HUP; printf 'ids:%d:%d:%d:%d:%s!\\n' \"$PPID\" \"$$\" \"$BASHPID\" \"$UID\" \"$HOME\"; exec sleep 300) & wait\n")
	out := terminalUntil(t, a, &pos, "!\r\n")
	m := regexp.MustCompile(`ids:(\d+):(\d+):(\d+):(\d+):(/[^!]+)!`).FindStringSubmatch(out)
	if m == nil {
		t.Fatal(out)
	}
	pos = 0
	sendTerminal(t, b, fmt.Sprintf("test \"$UID\" != %s && ! cat %s/private && ! cat /proc/%s/cmdline && ! touch /tmp/leak && case \"$(kill -0 %s 2>&1)\" in *'not permitted'*) printf 'login-%%s\\n' isolated;; esac\n", m[4], m[5], m[2], m[3]))
	terminalUntil(t, b, &pos, "login-isolated")
	helper, _ := strconv.Atoi(m[1])
	if helper <= 1 {
		t.Fatal(helper)
	}
	if err := syscall.Kill(helper, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	waitTerminal(t, a)
	for _, pid := range m[2:4] {
		status, err := os.ReadFile("/proc/" + pid + "/status")
		if !errors.Is(err, os.ErrNotExist) && !bytes.Contains(status, []byte("State:\tZ")) {
			t.Errorf("surviving job %s: %v", pid, err)
		}
	}
	if _, err := os.Stat(m[5]); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	sendTerminal(t, b, fmt.Sprintf("case \"$(kill -0 %s 2>&1)\" in *'No such process'*) printf 'gone-%%s\\n' visible;; esac\n", m[3]))
	terminalUntil(t, b, &pos, "gone-visible")
	sendTerminal(t, b, "printf 'still-%s\\n' alive\n")
	terminalUntil(t, b, &pos, "still-alive")
}

func TestIsolationTerminalRestartAndUIDCollision(t *testing.T) {
	h := terminalWorker(t, time.Minute)
	h.w.Close()
	dir := h.layout.Root + "/.terminal-abandoned"
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(h.cfg.Isolation.UserFile, dir+"/outside"); err != nil {
		t.Fatal(err)
	}
	collision := fmt.Sprintf("other:x:%d:1000::/:/bin/sh\n", isoBase+2*cliworker.FirstHomeForTest)
	if err := os.WriteFile(h.cfg.Isolation.Group, []byte(collision), 0o644); err != nil {
		t.Fatal(err)
	}
	w, err := cliworker.New(h.cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if _, err := os.Lstat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if _, err := os.Stat(h.cfg.Isolation.UserFile); err != nil {
		t.Fatal(err)
	}
	if _, err := w.OpenTerminal(t.Context(), terminalOwner(1), terminalSize); !errors.Is(err, cliworker.ErrTerminalDisabled) {
		t.Fatal(err)
	}
	owner := terminalOwner(1)
	owner.Account.User = 2
	if _, err := w.OpenTerminal(t.Context(), owner, terminalSize); !errors.Is(err, cliworker.ErrTerminalDisabled) {
		t.Fatal(err)
	}
}

func TestIsolationTerminalDrainsAfterExit(t *testing.T) {
	term := openTerminal(t, terminalWorker(t, time.Minute), 1)
	sendTerminal(t, term, "printf '%065536d' 1; printf 'last-%s\\n' output; exit\n")
	waitTerminal(t, term)
	var pos int64
	terminalUntil(t, term, &pos, "last-output")
	if pos < 65536 {
		t.Fatal("short output")
	}
	if _, _, err := term.Read(t.Context(), pos); !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
}

func liveProcessesOf(t *testing.T, uid int) []int {
	t.Helper()
	entries, err := os.ReadDir("/proc")
	if err != nil {
		t.Fatal(err)
	}
	var out []int
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		status, err := os.ReadFile("/proc/" + e.Name() + "/status")
		if err != nil {
			continue
		}
		var state string
		owner := -1
		for _, line := range strings.Split(string(status), "\n") {
			if rest, ok := strings.CutPrefix(line, "State:"); ok {
				state = strings.TrimSpace(rest)
			}
			if rest, ok := strings.CutPrefix(line, "Uid:"); ok {
				owner, _ = strconv.Atoi(strings.Fields(rest)[0])
			}
		}
		if owner == uid && !strings.HasPrefix(state, "Z") {
			out = append(out, pid)
		}
	}
	return out
}

func startAs(t *testing.T, w *cliworker.Worker, uid int, script string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.Dir = "/"
	id, err := strconv.ParseUint(strconv.Itoa(uid), 10, 32)
	if err != nil {
		t.Fatal(err)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uint32(id), Gid: uint32(id), Groups: []uint32{}}}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
	}()
	t.Cleanup(func() {
		_ = w.KillUIDForTest(uid)
		<-done
	})
	return cmd
}

func workerThreadsAllRoot(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		tasks, err := os.ReadDir("/proc/self/task")
		if err != nil {
			t.Fatal(err)
		}
		other := ""
		for _, task := range tasks {
			status, err := os.ReadFile("/proc/self/task/" + task.Name() + "/status")
			if err != nil {
				continue
			}
			for _, line := range strings.Split(string(status), "\n") {
				if rest, ok := strings.CutPrefix(line, "Uid:"); ok && strings.Fields(rest)[0] != "0" {
					other = task.Name() + ": " + line
				}
			}
		}
		if other == "" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("a worker thread kept another uid: %s", other)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestIsolationKillUIDLeavesNothingOfAForkingUID(t *testing.T) {
	h := terminalWorker(t, time.Minute)
	const uid = isoBase + cliworker.FirstHomeForTest + 777
	bystander := startAs(t, h.w, uid+1, "exec sleep 300")
	rootJob := exec.Command("sleep", "300")
	if err := rootJob.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = rootJob.Process.Kill()
		_ = rootJob.Wait()
	})
	storm := `i=0; while [ $i -lt 400 ]; do sh -c 'sleep 300 & sleep 300 & exit'; i=$((i+1)); done; exec sleep 300`
	for round := range 25 {
		startAs(t, h.w, uid, storm)
		time.Sleep(time.Duration(round%5) * 7 * time.Millisecond)
		if err := h.w.KillUIDForTest(uid); err != nil {
			t.Fatal(err)
		}
		if left := liveProcessesOf(t, uid); len(left) != 0 {
			t.Fatalf("round %d: %d processes of the uid survived: %v", round, len(left), left)
		}
		workerThreadsAllRoot(t)
	}
	for _, pid := range []int{bystander.Process.Pid, rootJob.Process.Pid} {
		if err := syscall.Kill(pid, 0); err != nil {
			t.Errorf("process %d of another uid was stopped: %v", pid, err)
		}
	}
}

func TestIsolationStartupSweepSparesImageAccountsInTheTerminalRange(t *testing.T) {
	h := terminalWorker(t, time.Minute)
	h.w.Close()
	const terminals = isoBase + 2*cliworker.FirstHomeForTest
	image, stray, cli, below, aboveImage := terminals+5, terminals+6, isoBase+cliworker.FirstHomeForTest+9, isoBase-1, terminals+7
	file, err := os.OpenFile(h.cfg.Isolation.UserFile, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fmt.Fprintf(file, "image:x:%d:1000::/:/bin/sh\nimage2:x:%d:1000::/:/bin/sh\n", image, aboveImage); err != nil {
		t.Fatal(err)
	}
	file.Close()
	for _, uid := range []int{image, aboveImage, stray, cli, below} {
		startAs(t, h.w, uid, "exec sleep 300")
	}
	w, err := cliworker.New(h.cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	for uid, want := range map[int]bool{image: true, aboveImage: true, below: true, stray: false, cli: false} {
		alive := len(liveProcessesOf(t, uid)) > 0
		if alive != want {
			t.Errorf("uid %d alive = %v, want %v", uid, alive, want)
		}
	}
}

func TestIsolationTerminalOutputEndsWithRevocationAfterTheShellExits(t *testing.T) {
	for name, revoke := range map[string]func(t *testing.T, h *isoHarness, cancel context.CancelFunc){
		"lifetime": func(_ *testing.T, _ *isoHarness, cancel context.CancelFunc) { cancel() },
		"forget": func(t *testing.T, h *isoHarness, _ context.CancelFunc) {
			if err := h.w.Forget(t.Context(), acct(1)); err != nil {
				t.Fatal(err)
			}
		},
		"restart": func(t *testing.T, h *isoHarness, _ context.CancelFunc) {
			next := cliworker.IdentityForTest(998)
			if err := h.w.Reconcile(t.Context(), bootCensus(next, time.Now(), map[int64]string{1: terminalOwner(1).Account.Identity})); err != nil {
				t.Fatal(err)
			}
		},
		"close": func(_ *testing.T, h *isoHarness, _ context.CancelFunc) { h.w.Close() },
	} {
		t.Run(name, func(t *testing.T) {
			h := terminalWorker(t, time.Minute)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			term, err := h.w.OpenTerminal(ctx, terminalOwner(1), terminalSize)
			if err != nil {
				t.Fatal(err)
			}
			defer term.Close()
			sendTerminal(t, term, "printf 'secret-%s\\n' output; exit\n")
			waitTerminal(t, term)
			var pos int64
			terminalUntil(t, term, &pos, "secret-output")
			revoke(t, h, cancel)
			if _, data, err := term.Read(t.Context(), 0); !errors.Is(err, cliworker.ErrTerminalEnded) || len(data) != 0 {
				t.Fatalf("output after revocation: %q, %v", data, err)
			}
		})
	}
}

func TestIsolationTerminalHasItsOwnProcessLimit(t *testing.T) {
	h := terminalWorker(t, time.Minute)
	term := openTerminal(t, h, 1)
	var pos int64
	sendTerminal(t, term, "printf 'limit=%s!\\n' \"$(ulimit -u)\"; for i in $(seq 1 400); do sleep 60 & done\n")
	out := terminalUntil(t, term, &pos, "fork: retry: Resource temporarily unavailable")
	if !strings.Contains(out, fmt.Sprintf("limit=%d!", cliworker.TerminalProcessLimitForTest)) {
		t.Errorf("the shell's limit: %q", out)
	}
	uid := isoBase + 2*cliworker.FirstHomeForTest
	n := len(liveProcessesOf(t, uid))
	if n > cliworker.TerminalProcessLimitForTest || n < cliworker.TerminalProcessLimitForTest/2 {
		t.Errorf("%d processes with a limit of %d", n, cliworker.TerminalProcessLimitForTest)
	}
}
