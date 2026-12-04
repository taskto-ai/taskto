package nodes

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/drain"
)

const (
	e2eBoot         = "00000000000000000000000000000b00"
	e2eInstallation = "00000000000000000000000000000c00"
	e2eUIDBase      = 210000
)

type e2e struct {
	*homeEnv
	host   browser.Host
	helper string
	socket string
}

func newE2E(t *testing.T) *e2e {
	t.Helper()
	if os.Geteuid() != 0 {
		t.Skip("the end to end test needs root (Linux); CI runs it in a container")
	}
	s, d := setup(t)
	extraWorkspaces(t, d)
	e := &e2e{homeEnv: &homeEnv{t: t, s: s, d: d, origin: startHomeOrigin(t), clock: newFakeHomeClock(), tracker: drain.New(), served: make(chan error, 1)}}
	base, err := os.MkdirTemp("/tmp", "hx")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(base) })
	for dir := base; dir != "/" && dir != os.TempDir(); dir = filepath.Dir(dir) {
		if err := os.Chmod(dir, 0o711); err != nil {
			t.Fatal(err)
		}
	}
	bin, etc, run := filepath.Join(base, "bin"), filepath.Join(base, "etc"), filepath.Join(base, "run")
	for _, dir := range []string{bin, etc, run} {
		if err := os.Mkdir(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Chmod(run, 0o711); err != nil {
		t.Fatal(err)
	}
	e.helper = filepath.Join(bin, "taskto-test")
	copyTestBinary(t, e.helper)
	bins := map[cliworker.CLI]string{}
	for _, cli := range cliworker.CLIs {
		path := filepath.Join(bin, string(cli))
		if err := os.Symlink(e.helper, path); err != nil {
			t.Fatal(err)
		}
		bins[cli] = path
	}
	for _, f := range []string{"passwd", "group"} {
		if err := os.WriteFile(filepath.Join(etc, f), []byte("root:x:0:0:root:/root:/bin/sh\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	e.socket = filepath.Join(run, "home.sock")
	w, err := cliworker.New(cliworker.Config{
		Layout:          cliworker.Layout{Root: filepath.Join(base, "homes")},
		Bins:            bins,
		Helper:          e.helper,
		Path:            "/usr/bin:/bin",
		StopGrace:       time.Second,
		Isolation:       &cliworker.Isolation{UIDBase: e2eUIDBase, UserFile: filepath.Join(etc, "passwd"), Group: filepath.Join(etc, "group")},
		HomeSocket:      e.socket,
		HomeSocketOwner: 0,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	if err := w.Reconcile(context.Background(), cliworker.Census{Owners: map[int64]string{}, Boot: e2eBoot, Installation: e2eInstallation, Before: time.Now()}); err != nil {
		t.Fatal(err)
	}
	e.host = w.BrowserHost(nil)
	ln, err := ListenHomeSocket(e.socket)
	if err != nil {
		t.Fatal(err)
	}
	go func() { e.served <- s.ServeHome(ln, e.tracker) }()
	t.Cleanup(func() {
		e.tracker.Stop()
		_ = s.Close()
	})
	return e
}

func copyTestBinary(t *testing.T, to string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	in, err := os.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}

func (e *e2e) account(user int64) cliowner.Account {
	return cliowner.Account{User: user, Identity: e.identity(user), Boot: e2eBoot, Installation: e2eInstallation}
}

func (e *e2e) uidOf(user int64) uint32 {
	e.t.Helper()
	raw, err := e.host.(interface {
		RouteUID(cliowner.Account) (int, error)
	}).RouteUID(e.account(user))
	if err != nil || raw <= 0 || raw > math.MaxInt32 {
		e.t.Fatalf("the worker's uid for user %d: %d %v", user, raw, err)
	}
	return uint32(int64(raw) & math.MaxUint32)
}

type e2eRelay struct {
	cmd    *exec.Cmd
	port   int
	groupW *os.File
	ackR   *os.File
	secret [32]byte
}

func osPipe(t *testing.T) (*os.File, *os.File) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close(); _ = w.Close() })
	return r, w
}

func (e *e2e) relay(user int64, secret []byte) *e2eRelay {
	e.t.Helper()
	r := &e2eRelay{}
	copy(r.secret[:], secret)
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		e.t.Fatal(err)
	}
	r.port = ln.Addr().(*net.TCPAddr).Port
	held, err := ln.(*net.TCPListener).File()
	_ = ln.Close()
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { _ = held.Close() })
	groupR, groupW := osPipe(e.t)
	ackR, ackW := osPipe(e.t)
	r.groupW, r.ackR = groupW, ackR
	secretCopy := r.secret
	r.cmd, err = e.host.Start(e.account(user), browser.ProcSpec{Program: browser.Route, Kind: browser.Personal, Route: &secretCopy}, []*os.File{held, groupR, ackW})
	_ = groupR.Close()
	_ = ackW.Close()
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() {
		_ = syscall.Kill(-r.cmd.Process.Pid, syscall.SIGKILL)
		_ = r.cmd.Wait()
	})
	return r
}

func (r *e2eRelay) handOff(t *testing.T, group int) {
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

type e2eClient struct {
	cmd   *exec.Cmd
	in    io.WriteCloser
	lines chan string
}

func (e *e2e) client(user int64, ownSession bool) *e2eClient {
	e.t.Helper()
	uid := e.uidOf(user)
	cmd := exec.Command(e.helper, e2eClientArg)
	cmd.Dir = "/"
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: ownSession, Setpgid: !ownSession, Credential: &syscall.Credential{Uid: uid, Gid: uid}}
	in, err := cmd.StdinPipe()
	if err != nil {
		e.t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		e.t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		e.t.Fatal(err)
	}
	c := &e2eClient{cmd: cmd, in: in, lines: make(chan string, 16)}
	go func() {
		sc := bufio.NewScanner(out)
		for sc.Scan() {
			c.lines <- sc.Text()
		}
		close(c.lines)
	}()
	e.t.Cleanup(func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return c
}

func (c *e2eClient) ask(t *testing.T, format string, args ...any) string {
	t.Helper()
	if _, err := fmt.Fprintf(c.in, format+"\n", args...); err != nil {
		t.Fatal(err)
	}
	select {
	case line, ok := <-c.lines:
		if !ok {
			t.Fatal("the client ended")
		}
		return line
	case <-time.After(10 * time.Second):
		t.Fatalf("the client never answered %q", fmt.Sprintf(format, args...))
		return ""
	}
}

func (e *e2e) browser(user, node int64) (*e2eRelay, *e2eClient) {
	e.t.Helper()
	g, err := e.s.HomeGrant(e.t.Context(), user, node, e.uidOf(user))
	if err != nil || g.Secret == nil {
		e.t.Fatalf("grant: %v", err)
	}
	r := e.relay(user, g.Secret)
	c := e.client(user, true)
	r.handOff(e.t, c.cmd.Process.Pid)
	return r, c
}

func (c *e2eClient) connect(t *testing.T, r *e2eRelay, target string) string {
	t.Helper()
	return c.ask(t, "connect %d %s", r.port, target)
}

func (e *e2e) connectOrigin(c *e2eClient, r *e2eRelay) string {
	return c.connect(e.t, r, e.origin.target())
}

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

func captureLogs(t *testing.T) *lockedBuffer {
	t.Helper()
	buf := &lockedBuffer{}
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })
	return buf
}

func readExactly(t *testing.T, c net.Conn, n int) string {
	t.Helper()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	buf := make([]byte, n)
	if _, err := io.ReadFull(c, buf); err != nil {
		t.Fatalf("the origin read: %v", err)
	}
	return string(buf)
}

func TestE2EABrowserReachesAnOriginThroughTheRealRelayServerAndNode(t *testing.T) {
	logs := captureLogs(t)
	e := newE2E(t)
	node := e.node(1, 1)
	e.tunnel(1, node)
	g, err := e.s.HomeGrant(t.Context(), 1, node, e.uidOf(1))
	if err != nil {
		t.Fatal(err)
	}
	r := e.relay(1, g.Secret)
	c := e.client(1, true)
	r.handOff(t, c.cmd.Process.Pid)

	if got := e.connectOrigin(c, r); !strings.HasPrefix(got, "HTTP/1.1 200") {
		t.Fatalf("CONNECT: %q", got)
	}
	site := e.origin.next(t)
	if got := c.ask(t, "send ping"); got != "sent" {
		t.Fatal(got)
	}
	if got := readExactly(t, site, 4); got != "ping" {
		t.Fatalf("the site read %q", got)
	}
	if _, err := site.Write([]byte("pong")); err != nil {
		t.Fatal(err)
	}
	if got := c.ask(t, "recv 4"); got != "got pong" {
		t.Fatalf("the browser read %q", got)
	}
	if got := c.ask(t, "shutdown"); got != "shut" {
		t.Fatal(got)
	}
	_ = site.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := site.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("the browser's half-close didn't reach the site: %v", err)
	}
	if e.asked.Load() != 1 {
		t.Fatalf("the node was asked %d times", e.asked.Load())
	}
	for name, secret := range map[string]string{
		"the secret in hex":    hex.EncodeToString(g.Secret),
		"the secret in base64": base64.StdEncoding.EncodeToString(g.Secret),
		"the site's address":   e.origin.target(),
		"the site's port":      "port=" + strconv.Itoa(e.origin.port()),
	} {
		if strings.Contains(logs.String(), secret) {
			t.Errorf("the logs hold %s", name)
		}
	}
}

func TestE2EOnlyTheBrowsersOwnSessionAndPersonCanUseTheRelay(t *testing.T) {
	e := newE2E(t)
	nodeA, nodeB := e.node(1, 1), e.node(2, 2)
	e.tunnel(1, nodeA)
	e.tunnel(2, nodeB)
	r, browserA := e.browser(1, nodeA)

	command := e.client(1, true)
	if got := e.connectOrigin(command, r); got != "eof" {
		t.Errorf("the same person's command in another session got %q", got)
	}
	other := e.client(2, true)
	if got := e.connectOrigin(other, r); got != "eof" {
		t.Errorf("another person's process got %q", got)
	}
	if e.asked.Load() != 0 {
		t.Fatalf("the node was asked %d times for processes that aren't the browser", e.asked.Load())
	}
	if got := e.connectOrigin(browserA, r); !strings.HasPrefix(got, "HTTP/1.1 200") {
		t.Fatalf("the browser: %q", got)
	}
	e.origin.next(t)
}

func TestE2EEachPersonsBrowserReachesOnlyTheirOwnComputer(t *testing.T) {
	e := newE2E(t)
	nodeA, nodeB := e.node(1, 1), e.node(2, 2)
	var askedA, askedB atomic.Int64
	count := func(n *atomic.Int64) func(http.Handler) http.Handler {
		return func(h http.Handler) http.Handler { return countingHandler{next: h, asked: n} }
	}
	e.tunnelWith(1, nodeA, count(&askedA), nil)
	e.tunnelWith(2, nodeB, count(&askedB), nil)
	rA, browserA := e.browser(1, nodeA)
	rB, browserB := e.browser(2, nodeB)
	if got := e.connectOrigin(browserA, rA); !strings.HasPrefix(got, "HTTP/1.1 200") {
		t.Fatalf("A: %q", got)
	}
	e.origin.next(t)
	if askedA.Load() != 1 || askedB.Load() != 0 {
		t.Fatalf("after A's stream: A %d B %d", askedA.Load(), askedB.Load())
	}
	if got := e.connectOrigin(browserB, rB); !strings.HasPrefix(got, "HTTP/1.1 200") {
		t.Fatalf("B: %q", got)
	}
	e.origin.next(t)
	if askedA.Load() != 1 || askedB.Load() != 1 {
		t.Fatalf("after B's stream: A %d B %d", askedA.Load(), askedB.Load())
	}
}

func TestE2EASecretPresentedFromAnotherUnixUserOrForAnotherUidIsRefused(t *testing.T) {
	e := newE2E(t)
	nodeA, nodeB := e.node(1, 1), e.node(2, 2)
	e.tunnel(1, nodeA)
	e.tunnel(2, nodeB)
	g, err := e.s.HomeGrant(t.Context(), 1, nodeA, e.uidOf(1))
	if err != nil {
		t.Fatal(err)
	}
	stolen := e.relay(2, g.Secret)
	browserB := e.client(2, true)
	stolen.handOff(t, browserB.cmd.Process.Pid)
	if got := e.connectOrigin(browserB, stolen); !strings.HasPrefix(got, "HTTP/1.1 403") {
		t.Fatalf("A's secret from B's Unix user: %q", got)
	}

	wrong, err := e.s.HomeGrant(t.Context(), 2, nodeB, e.uidOf(2)+1)
	if err != nil {
		t.Fatal(err)
	}
	mismatched := e.relay(2, wrong.Secret)
	browserB2 := e.client(2, true)
	mismatched.handOff(t, browserB2.cmd.Process.Pid)
	if got := e.connectOrigin(browserB2, mismatched); !strings.HasPrefix(got, "HTTP/1.1 403") {
		t.Fatalf("a grant for another uid: %q", got)
	}
	if e.asked.Load() != 0 {
		t.Fatalf("the node was asked %d times", e.asked.Load())
	}
}

func TestE2EARevokedGrantEndsTheOpenStreamAndRefusesTheNextOne(t *testing.T) {
	e := newE2E(t)
	node := e.node(1, 1)
	e.tunnel(1, node)
	r, c := e.browser(1, node)
	if got := e.connectOrigin(c, r); !strings.HasPrefix(got, "HTTP/1.1 200") {
		t.Fatal(got)
	}
	e.origin.next(t)
	e.s.RevokeHome(1)
	if got := c.ask(t, "eof"); got != "eof" {
		t.Fatalf("the stream survived the revocation: %q", got)
	}
	if got := e.connectOrigin(c, r); !strings.HasPrefix(got, "HTTP/1.1 403") {
		t.Fatalf("a new stream after the revocation: %q", got)
	}
	if e.asked.Load() != 1 {
		t.Fatalf("the node was asked %d times", e.asked.Load())
	}
}

func TestE2EANodeThatDoesNotReportTheHomeConnectionIsNeverAsked(t *testing.T) {
	e := newE2E(t)
	node := e.node(1, 1)
	e.noHome.Store(true)
	e.tunnel(1, node)
	r, c := e.browser(1, node)
	if got := e.connectOrigin(c, r); !strings.HasPrefix(got, "HTTP/1.1 502") {
		t.Fatalf("a node that doesn't report it: %q", got)
	}
	if e.asked.Load() != 0 {
		t.Fatal("the node was asked")
	}
}

func TestE2EShuttingDownEndsTheOpenStreamAHalfOpenConnectionAndTheSocket(t *testing.T) {
	e := newE2E(t)
	node := e.node(1, 1)
	e.tunnel(1, node)
	r, c := e.browser(1, node)
	if got := e.connectOrigin(c, r); !strings.HasPrefix(got, "HTTP/1.1 200") {
		t.Fatal(got)
	}
	site := e.origin.next(t)
	half, err := net.Dial("unix", e.socket)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := half.Write([]byte("TTH")); err != nil {
		t.Fatal(err)
	}
	e.tracker.Stop()
	if err := e.tracker.Wait(5 * time.Second); err != nil {
		t.Fatalf("the drain: %v", err)
	}
	if got := c.ask(t, "eof"); got != "eof" {
		t.Errorf("the open stream survived: %q", got)
	}
	_ = site.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := site.Read(make([]byte, 1)); err == nil || isTimeout(err) {
		t.Errorf("the site's connection survived: %v", err)
	}
	_ = half.SetReadDeadline(time.Now().Add(5 * time.Second))
	if _, err := half.Read(make([]byte, 1)); err == nil || isTimeout(err) {
		t.Errorf("the half-open connection survived: %v", err)
	}
	select {
	case err := <-e.served:
		if err != nil {
			t.Fatalf("ServeHome: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("ServeHome kept running")
	}
	if _, err := os.Lstat(e.socket); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the socket stayed: %v", err)
	}
}
