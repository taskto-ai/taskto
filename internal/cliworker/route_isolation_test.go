//go:build linux

package cliworker_test

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/homewire"
)

type routeHarness struct {
	*isoHarness
	run     string
	socket  string
	mu      sync.Mutex
	records [][]byte
	status  byte
	dial    func(host string, port int) net.Conn
}

func newRouteHarness(t *testing.T) *routeHarness {
	t.Helper()
	rh := &routeHarness{status: homewire.StatusRefused}
	rh.isoHarness = newIsolatedWith(t, func(cfg *cliworker.Config, base string) {
		rh.run = filepath.Join(base, "run")
		if err := os.Mkdir(rh.run, 0o755); err != nil {
			t.Fatal(err)
		}
		rh.socket = filepath.Join(rh.run, "home.sock")
		cfg.HomeSocket = rh.socket
		cfg.HomeSocketOwner = 0
	})
	rh.introduce(t, 1, 2)
	ln, err := net.Listen("unix", rh.socket)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(rh.socket, 0o666); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go rh.serve(c)
		}
	}()
	return rh
}

func (rh *routeHarness) serve(c net.Conn) {
	defer c.Close()
	head := make([]byte, 4+1+homewire.SecretSize+2+1)
	if _, err := io.ReadFull(c, head); err != nil {
		return
	}
	host := make([]byte, head[len(head)-1])
	if _, err := io.ReadFull(c, host); err != nil {
		return
	}
	rh.mu.Lock()
	rh.records = append(rh.records, append(head, host...))
	status, dial := rh.status, rh.dial
	rh.mu.Unlock()
	if dial == nil {
		_, _ = c.Write([]byte{status})
		return
	}
	port := int(head[len(head)-3])<<8 | int(head[len(head)-2])
	up := dial(string(host), port)
	if up == nil {
		_, _ = c.Write([]byte{homewire.StatusRefused})
		return
	}
	defer up.Close()
	if _, err := c.Write([]byte{homewire.StatusOK}); err != nil {
		return
	}
	done := make(chan struct{}, 2)
	go func() { _, _ = io.Copy(up, c); done <- struct{}{} }()
	go func() { _, _ = io.Copy(c, up); done <- struct{}{} }()
	<-done
}

func (rh *routeHarness) prefaces() [][]byte {
	rh.mu.Lock()
	defer rh.mu.Unlock()
	return append([][]byte(nil), rh.records...)
}

type relay struct {
	cmd    *exec.Cmd
	port   int
	groupW *os.File
	ackR   *os.File
	held   *os.File
	secret [homewire.SecretSize]byte
}

func (rh *routeHarness) startRelay(t *testing.T, user int64) *relay {
	t.Helper()
	r := &relay{}
	if _, err := rand.Read(r.secret[:]); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	r.port = ln.Addr().(*net.TCPAddr).Port
	r.held, err = ln.(*net.TCPListener).File()
	ln.Close()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.held.Close() })
	groupR, groupW := osPipe(t)
	ackR, ackW := osPipe(t)
	r.groupW, r.ackR = groupW, ackR
	host := rh.w.BrowserHost(nil)
	secret := r.secret
	r.cmd, err = host.Start(acct(user), browser.ProcSpec{Program: browser.Route, Kind: browser.Personal, Route: &secret}, []*os.File{r.held, groupR, ackW})
	groupR.Close()
	ackW.Close()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = syscall.Kill(-r.cmd.Process.Pid, syscall.SIGKILL)
		_ = r.cmd.Wait()
	})
	return r
}

func osPipe(t *testing.T) (*os.File, *os.File) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close(); w.Close() })
	return r, w
}

func (r *relay) handOff(t *testing.T, group int) {
	t.Helper()
	if _, err := fmt.Fprintf(r.groupW, "%d\n", group); err != nil {
		t.Fatal(err)
	}
	b := make([]byte, 3)
	_ = r.ackR.SetReadDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.ReadFull(r.ackR, b); err != nil || string(b) != "ok\n" {
		t.Fatalf("the relay's confirmation: %q %v", b, err)
	}
}

const routeClientScript = `trap '' PIPE; read port; { exec 3<>/dev/tcp/127.0.0.1/$port; } 2>/dev/null || { echo CONNECT_FAILED; exit; }; printf 'CONNECT secret-host.invalid:443 HTTP/1.1\r\nHost: x\r\n\r\n' >&3 2>/dev/null || { echo WRITE_FAILED; exit; }; line=; IFS= read -r -t "${ROUTE_CLIENT_WAIT:-8}" -u 3 line; rc=$?; if [ $rc -eq 0 ]; then echo "$line"; elif [ $rc -gt 128 ]; then echo TIMEOUT; elif [ -n "$line" ]; then echo "PARTIAL:$line"; else echo EOF; fi`

type client struct {
	cmd *exec.Cmd
	in  io.WriteCloser
	out *bufio.Reader
}

func (rh *routeHarness) client(t *testing.T, user int64, newSession bool) *client {
	t.Helper()
	cmd := exec.Command("bash", "-c", routeClientScript)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: newSession, Setpgid: !newSession, Credential: rh.credential(t, user)}
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return &client{cmd: cmd, in: in, out: bufio.NewReader(out)}
}

func (c *client) connect(t *testing.T, port int) string {
	t.Helper()
	if _, err := fmt.Fprintf(c.in, "%d\n", port); err != nil {
		t.Fatal(err)
	}
	line, err := c.out.ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(line)
}

func readRequest(c net.Conn) {
	br := bufio.NewReader(c)
	for range 3 {
		if _, err := br.ReadString('\n'); err != nil {
			return
		}
	}
}

func runRouteClientScript(t *testing.T, port int) string {
	t.Helper()
	cmd := exec.Command("bash", "-c", routeClientScript)
	cmd.Env = append(os.Environ(), "ROUTE_CLIENT_WAIT=1")
	cmd.Stdin = strings.NewReader(strconv.Itoa(port) + "\n")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("the client script: %v", err)
	}
	return strings.TrimRight(string(out), "\r\n")
}

func TestIsolationTheRouteClientScriptTellsARefusalFromSilenceAndPartialReplies(t *testing.T) {
	dead, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadPort := dead.Addr().(*net.TCPAddr).Port
	dead.Close()
	for name, tc := range map[string]struct {
		behave func(net.Conn, <-chan struct{})
		port   int
		want   string
	}{
		"nothing listens": {nil, deadPort, "CONNECT_FAILED"},
		"silence":         {func(c net.Conn, stop <-chan struct{}) { <-stop }, 0, "TIMEOUT"},
		"an empty close":  {func(c net.Conn, _ <-chan struct{}) { readRequest(c) }, 0, "EOF"},
		"a partial reply": {func(c net.Conn, _ <-chan struct{}) {
			readRequest(c)
			_, _ = io.WriteString(c, "HTTP/1.1 403")
		}, 0, "PARTIAL:HTTP/1.1 403"},
		"a reply of one space": {func(c net.Conn, _ <-chan struct{}) {
			readRequest(c)
			_, _ = io.WriteString(c, " ")
		}, 0, "PARTIAL: "},
		"a full reply": {func(c net.Conn, _ <-chan struct{}) {
			readRequest(c)
			_, _ = io.WriteString(c, "HTTP/1.1 403 Forbidden\r\n")
		}, 0, "HTTP/1.1 403 Forbidden"},
	} {
		t.Run(name, func(t *testing.T) {
			port := tc.port
			if tc.behave != nil {
				ln, err := net.Listen("tcp4", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				port = ln.Addr().(*net.TCPAddr).Port
				stop := make(chan struct{})
				var wg sync.WaitGroup
				t.Cleanup(func() { close(stop); ln.Close(); wg.Wait() })
				wg.Add(1)
				go func() {
					defer wg.Done()
					c, err := ln.Accept()
					if err != nil {
						return
					}
					defer c.Close()
					tc.behave(c, stop)
				}()
			}
			if got := runRouteClientScript(t, port); got != tc.want {
				t.Errorf("the client reported %q, want %q", got, tc.want)
			}
		})
	}
}

func refusedByTheRelay(got string) bool { return got == "EOF" || got == "WRITE_FAILED" }

func TestIsolationRouteListenerRefusesOtherUsersAndOtherSessions(t *testing.T) {
	rh := newRouteHarness(t)
	r := rh.startRelay(t, 1)
	browserProc := rh.client(t, 1, true)
	r.handOff(t, browserProc.cmd.Process.Pid)

	other := rh.client(t, 2, true)
	if got := other.connect(t, r.port); !refusedByTheRelay(got) {
		t.Errorf("another person's process got %q", got)
	}
	cli := rh.client(t, 1, true)
	if got := cli.connect(t, r.port); !refusedByTheRelay(got) {
		t.Errorf("the same person's command in another session got %q", got)
	}
	sameSession := rh.client(t, 1, false)
	if got := sameSession.connect(t, r.port); !refusedByTheRelay(got) {
		t.Errorf("the same person's command in the worker's session got %q", got)
	}
	if n := len(rh.prefaces()); n != 0 {
		t.Fatalf("home.sock was asked %d times for processes that aren't the browser", n)
	}
	if got := browserProc.connect(t, r.port); !strings.HasPrefix(got, "HTTP/1.1 403") {
		t.Fatalf("the browser got %q", got)
	}
	got := rh.prefaces()
	want, _ := homewire.AppendPreface(nil, r.secret, "secret-host.invalid", 443)
	if len(got) != 1 || !bytes.Equal(got[0], want) {
		t.Errorf("home.sock was sent %x, want %x", got, want)
	}
}

func TestIsolationTheRelayStartsAsItsPersonAndKeepsItsSecret(t *testing.T) {
	rh := newRouteHarness(t)
	r := rh.startRelay(t, 1)
	pid := r.cmd.Process.Pid
	b64 := base64.StdEncoding.EncodeToString(r.secret[:])
	browserProc := rh.client(t, 1, true)
	r.handOff(t, browserProc.cmd.Process.Pid)

	uid := rh.uid(1)
	status, _ := os.ReadFile(fmt.Sprintf("/proc/%d/status", pid))
	if !strings.Contains(string(status), fmt.Sprintf("Uid:\t%d\t%d", uid, uid)) {
		t.Errorf("the relay doesn't run as its person: %s", status)
	}
	tasks, err := os.ReadDir(fmt.Sprintf("/proc/%d/task", pid))
	if err != nil || len(tasks) == 0 {
		t.Fatalf("the relay's threads can't be listed: %d %v", len(tasks), err)
	}
	for _, task := range tasks {
		s, err := os.ReadFile(fmt.Sprintf("/proc/%d/task/%s/status", pid, task.Name()))
		if err != nil {
			t.Fatalf("thread %s: %v", task.Name(), err)
		}
		if !strings.Contains(string(s), "NoNewPrivs:\t1") {
			t.Errorf("thread %s can gain privileges", task.Name())
		}
	}
	cmdline, _ := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if bytes.Contains(cmdline, []byte(b64)) || bytes.Contains(cmdline, r.secret[:]) {
		t.Error("the command line holds the secret")
	}
	sameUserCannotRead(t, uid, pid)
}

func sameUserCannotRead(t *testing.T, uid, pid int) {
	t.Helper()
	for _, name := range []string{"environ", "mem", "fd/0", "fd/1", "fd/3", "maps"} {
		out, err := exec.Command("setpriv", "--reuid", strconv.Itoa(uid), "--regid", strconv.Itoa(uid), "--clear-groups", "cat", fmt.Sprintf("/proc/%d/%s", pid, name)).CombinedOutput()
		if err == nil || !strings.Contains(string(out), "Permission denied") {
			t.Errorf("the person's own commands can read /proc/%d/%s: %v %q", pid, name, err, out)
		}
	}
}

func TestIsolationTheRelayProtectsItselfBeforeItReadsTheSecret(t *testing.T) {
	rh := newRouteHarness(t)
	cmd := exec.Command(rh.cfg.Helper, cliworker.HelperArg, cliworker.RouteArg)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Credential: rh.credential(t, 1)}
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { in.Close(); _ = cmd.Process.Kill(); _ = cmd.Wait() })
	ready := make([]byte, 6)
	if _, err := io.ReadFull(out, ready); err != nil || string(ready) != "ready\n" {
		t.Fatalf("%q %v %s", ready, err, stderr.String())
	}
	sameUserCannotRead(t, rh.uid(1), cmd.Process.Pid)
}

func TestIsolationTheRelayRefusesToRunAsRoot(t *testing.T) {
	rh := newRouteHarness(t)
	cmd := exec.Command(rh.cfg.Helper, cliworker.HelperArg, cliworker.RouteArg)
	in, _ := cmd.StdinPipe()
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 2 {
			t.Errorf("exit: %v", err)
		}
	case <-time.After(10 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("the relay is waiting for its request as root")
	}
	in.Close()
	if stdout.Len() != 0 || strings.TrimSpace(stderr.String()) != "cli-helper: route: refused to run as root" {
		t.Errorf("stdout %q stderr %q", stdout.String(), stderr.String())
	}
}

func TestIsolationTheWorkerRoutesOnlyThroughItsOwnSocket(t *testing.T) {
	type setup func(run, socket string) (path string, owner int)
	listen := func(socket string) {
		ln, err := net.Listen("unix", socket)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = ln.Close() })
	}
	for name, tc := range map[string]struct {
		setup   setup
		ok      bool
		noIso   bool
		testing bool
	}{
		"a healthy setup":      {func(run, socket string) (string, int) { listen(socket); return socket, 0 }, true, false, false},
		"no isolation":         {func(run, socket string) (string, int) { listen(socket); return socket, 0 }, false, true, false},
		"the testing browser":  {func(run, socket string) (string, int) { listen(socket); return socket, 0 }, false, false, true},
		"no socket configured": {func(run, socket string) (string, int) { return "", 0 }, false, false, false},
		"no such socket":       {func(run, socket string) (string, int) { return socket, 0 }, false, false, false},
		"a regular file": {func(run, socket string) (string, int) {
			if err := os.WriteFile(socket, nil, 0o666); err != nil {
				t.Fatal(err)
			}
			return socket, 0
		}, false, false, false},
		"a socket of another owner": {func(run, socket string) (string, int) { listen(socket); return socket, 999 }, false, false, false},
		"a group-writable directory": {func(run, socket string) (string, int) {
			listen(socket)
			if err := os.Chmod(run, 0o775); err != nil {
				t.Fatal(err)
			}
			return socket, 0
		}, false, false, false},
		"a world-writable directory": {func(run, socket string) (string, int) {
			listen(socket)
			if err := os.Chmod(run, 0o777); err != nil {
				t.Fatal(err)
			}
			return socket, 0
		}, false, false, false},
		"a link to a socket": {func(run, socket string) (string, int) {
			listen(socket + ".real")
			if err := os.Symlink(socket+".real", socket); err != nil {
				t.Fatal(err)
			}
			return socket, 0
		}, false, false, false},
	} {
		t.Run(name, func(t *testing.T) {
			var host browser.Host
			h := newIsolatedWith(t, func(cfg *cliworker.Config, base string) {
				run := filepath.Join(base, "run")
				if err := os.Mkdir(run, 0o755); err != nil {
					t.Fatal(err)
				}
				cfg.HomeSocket, cfg.HomeSocketOwner = tc.setup(run, filepath.Join(run, "home.sock"))
				if tc.noIso {
					cfg.Isolation = nil
				}
			})
			h.introduce(t, 1)
			host = h.w.BrowserHost(nil)
			var secret [homewire.SecretSize]byte
			r, w, _ := os.Pipe()
			t.Cleanup(func() { r.Close(); w.Close() })
			kind := browser.Personal
			if tc.testing {
				kind = browser.Testing
			}
			cmd, err := host.Start(acct(1), browser.ProcSpec{Program: browser.Route, Kind: kind, Route: &secret}, []*os.File{r, r, w})
			if cmd != nil {
				_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
				_ = cmd.Wait()
			}
			uid, uidErr := host.(interface {
				RouteUID(cliowner.Account) (int, error)
			}).RouteUID(acct(1))
			if tc.testing {
				uidErr = browser.ErrRouteUnavailable
			}
			if tc.ok {
				if err != nil && !strings.Contains(err.Error(), "route's helper") {
					t.Errorf("start: %v", err)
				}
				if uidErr != nil || uid != h.uid(1) {
					t.Errorf("uid %d, %v (want %d)", uid, uidErr, h.uid(1))
				}
				return
			}
			if !errors.Is(err, browser.ErrRouteUnavailable) || !errors.Is(uidErr, browser.ErrRouteUnavailable) {
				t.Errorf("start: %v, uid: %v", err, uidErr)
			}
		})
	}
}

func TestIsolationRouteDiagnosticsStayClosed(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })
	rh := newRouteHarness(t)
	rh.status = homewire.StatusFailed
	r := rh.startRelay(t, 1)
	browserProc := rh.client(t, 1, true)
	r.handOff(t, browserProc.cmd.Process.Pid)
	if got := browserProc.connect(t, r.port); !strings.HasPrefix(got, "HTTP/1.1 502") {
		t.Fatalf("%q", got)
	}
	cliworker.LogRouteForTest(strings.NewReader("cli-helper: route: no listener\nreached secret-host.invalid:443 from 203.0.113.9\n"), 1)
	time.Sleep(100 * time.Millisecond)
	out := logs.String()
	for _, leak := range []string{"secret-host", "203.0.113", base64.StdEncoding.EncodeToString(r.secret[:]), strconv.Itoa(r.port)} {
		if strings.Contains(out, leak) {
			t.Errorf("the log holds %q:\n%s", leak, out)
		}
	}
	if !strings.Contains(out, "no listener") {
		t.Errorf("the closed code wasn't logged:\n%s", out)
	}
}

func TestIsolationTheRelayLetsGoOfItsInputAndOutputOnceItHasItsRequest(t *testing.T) {
	rh := newRouteHarness(t)
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	held, err := ln.(*net.TCPListener).File()
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { held.Close() })
	groupR, groupW := osPipe(t)
	ackR, ackW := osPipe(t)
	cmd := exec.Command(rh.cfg.Helper, cliworker.HelperArg, cliworker.RouteArg)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Credential: rh.credential(t, 1)}
	cmd.ExtraFiles = []*os.File{held, groupR, ackW}
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	groupR.Close()
	ackW.Close()
	ready := make([]byte, 6)
	if _, err := io.ReadFull(out, ready); err != nil || string(ready) != "ready\n" {
		t.Fatalf("%q %v", ready, err)
	}
	var secret [homewire.SecretSize]byte
	request := fmt.Sprintf(`{"socket":%q,"secret":%q}`+"\n", rh.socket, base64.StdEncoding.EncodeToString(secret[:]))
	if _, err := io.WriteString(in, request); err != nil {
		t.Fatal(err)
	}
	eof := make(chan error, 1)
	go func() { _, err := io.ReadAll(out); eof <- err }()
	select {
	case err := <-eof:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the relay kept its output open")
	}
	eventually(t, "the relay still holds its input", func() bool {
		_, err := io.WriteString(in, "x")
		return errors.Is(err, syscall.EPIPE)
	})
	r := &relay{cmd: cmd, port: port, groupW: groupW, ackR: ackR}
	browserProc := rh.client(t, 1, true)
	r.handOff(t, browserProc.cmd.Process.Pid)
	if got := browserProc.connect(t, port); !strings.HasPrefix(got, "HTTP/1.1 403") {
		t.Errorf("the relay no longer serves the browser: %q", got)
	}
}
