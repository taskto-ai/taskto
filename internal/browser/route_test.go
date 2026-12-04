//go:build unix

package browser

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliowner"
)

func fakeRoute(logPath string) {
	logf := func(format string, args ...any) {
		f, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err == nil {
			fmt.Fprintf(f, format+"\n", args...)
			f.Close()
		}
	}
	logf("route %d", os.Getpid())
	mode := os.Getenv("TASKTO_FAKE_ROUTE_MODE")
	if mode == "exit" {
		os.Exit(3)
	}
	if ms, err := strconv.Atoi(mode); err == nil {
		time.Sleep(time.Duration(ms) * time.Millisecond)
	}
	line, _ := bufio.NewReader(os.NewFile(4, "group")).ReadString('\n')
	logf("group %s", strings.TrimSpace(line))
	switch mode {
	case "noack":
	case "badack":
		_, _ = os.NewFile(5, "ack").WriteString("no\n")
	default:
		_, _ = os.NewFile(5, "ack").WriteString("ok\n")
	}
	runUntilStopped()
}

type routeFake struct {
	fakeHost
	mode      string
	uid       int
	failRoute error
	failVNC   error
	child     bool
	delayVNC  time.Duration
	vncAt     chan struct{}
	vncOnce   sync.Once
	dial      func(ctx context.Context) (io.ReadWriteCloser, error)

	mu    sync.Mutex
	specs []ProcSpec
}

func newRouteFake(t *testing.T, mode string) *routeFake {
	t.Helper()
	return &routeFake{fakeHost: fakeHost{log: filepath.Join(t.TempDir(), "log")}, mode: mode, uid: 100007}
}

func (h *routeFake) RouteUID(cliowner.Account) (int, error) { return h.uid, nil }

func (h *routeFake) DialVNC(ctx context.Context, a cliowner.Account) (io.ReadWriteCloser, error) {
	if h.dial != nil {
		return h.dial(ctx)
	}
	return h.fakeHost.DialVNC(ctx, a)
}

func (h *routeFake) Start(a cliowner.Account, spec ProcSpec, extra []*os.File) (*exec.Cmd, error) {
	if spec.Program == Route && h.failRoute != nil {
		return nil, h.failRoute
	}
	if spec.Program == X11vnc && h.failVNC != nil {
		return nil, h.failVNC
	}
	if spec.Program == X11vnc && h.vncAt != nil {
		h.vncOnce.Do(func() { close(h.vncAt) })
	}
	if spec.Program == X11vnc && h.delayVNC > 0 {
		time.Sleep(h.delayVNC)
	}
	h.mu.Lock()
	h.specs = append(h.specs, spec)
	h.mu.Unlock()
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(exe)
	mode := h.mode
	if mode == "noack-first" {
		mode = ""
		if spec.Route != nil && spec.Route[0] == 1 {
			mode = "noack"
		}
	}
	cmd.Env = append(os.Environ(), "TASKTO_FAKE_PROGRAM="+string(spec.Program), "TASKTO_FAKE_LOG="+h.log, "TASKTO_FAKE_ROUTE_MODE="+mode)
	if h.child {
		cmd.Env = append(cmd.Env, "TASKTO_FAKE_CHILD=1")
	}
	cmd.ExtraFiles = extra
	NewGroup(cmd)
	return cmd, cmd.Start()
}

func (h *routeFake) programs() []Program {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []Program
	for _, s := range h.specs {
		out = append(out, s.Program)
	}
	return out
}

func (h *routeFake) logLines(t *testing.T) []string {
	t.Helper()
	b, err := os.ReadFile(h.log)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Split(strings.TrimSpace(string(b)), "\n")
}

func (h *routeFake) count(t *testing.T, prefix string) int {
	n := 0
	for _, l := range h.logLines(t) {
		if strings.HasPrefix(l, prefix+" ") {
			n++
		}
	}
	return n
}

func secretOf(b byte) []byte { return bytes.Repeat([]byte{b}, RouteSecretSize) }

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestCommandHasNoProxyUnlessRouted(t *testing.T) {
	p := HomePaths(t.TempDir())
	argv, _, err := Command(p, ProcSpec{Program: Chromium, Kind: Personal}, "/bin/chromium", "/bin")
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range argv {
		if strings.Contains(a, "proxy") || strings.Contains(a, "webrtc") || strings.Contains(a, "host-resolver") {
			t.Errorf("an unrouted browser has %q", a)
		}
	}
	argv, _, err = Command(p, ProcSpec{Program: Chromium, Kind: Personal, ProxyPort: 4321}, "/bin/chromium", "/bin")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"--proxy-server=http://127.0.0.1:4321",
		"--proxy-bypass-list=<-loopback>",
		"--force-webrtc-ip-handling-policy=disable_non_proxied_udp",
		"--host-resolver-rules=MAP * ~NOTFOUND , EXCLUDE 127.0.0.1",
	} {
		if !slices.Contains(argv, want) {
			t.Errorf("a routed browser lacks %q in %q", want, argv)
		}
	}
	if argv[len(argv)-1] != "about:blank" {
		t.Errorf("the page is not last: %q", argv)
	}
}

func TestTheTestingBrowserNeverRoutes(t *testing.T) {
	secret := [RouteSecretSize]byte{1}
	for name, spec := range map[string]ProcSpec{
		"proxy on testing":      {Program: Chromium, Kind: Testing, ProxyPort: 80},
		"proxy on xvfb":         {Program: Xvfb, Kind: Personal, ProxyPort: 80},
		"proxy zero is none":    {Program: Chromium, Kind: Personal, ProxyPort: 0},
		"port too big":          {Program: Chromium, Kind: Personal, ProxyPort: 65536},
		"negative port":         {Program: Chromium, Kind: Personal, ProxyPort: -1},
		"route on testing":      {Program: Route, Kind: Testing, Route: &secret},
		"route without secret":  {Program: Route, Kind: Personal},
		"secret on chromium":    {Program: Chromium, Kind: Personal, Route: &secret},
		"route has no argv":     {Program: Route, Kind: Personal, Route: &secret},
		"route with a port":     {Program: Route, Kind: Personal, Route: &secret, ProxyPort: 80},
		"secret on the display": {Program: X11vnc, Kind: Personal, Route: &secret},
	} {
		err := spec.check()
		if name == "route has no argv" {
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
			_, _, err = Command(HomePaths(t.TempDir()), spec, "/bin/x", "/bin")
		}
		if name == "proxy zero is none" {
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
			continue
		}
		if err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	h := newRouteFake(t, "")
	m := NewManager(Config{Host: h})
	t.Cleanup(m.Close)
	var bad *BadAction
	if err := m.Start(context.Background(), acct(1), Testing, WithRoute(secretOf(1))); !errors.As(err, &bad) {
		t.Errorf("a routed testing browser: %v", err)
	}
	if _, err := m.Do(context.Background(), acct(1), Action{Op: OpTabs, Browser: Testing}, WithRoute(secretOf(1))); !errors.As(err, &bad) {
		t.Errorf("a routed action on the testing browser: %v", err)
	}
	if err := m.Start(context.Background(), acct(1), Personal, WithRoute([]byte("short"))); !errors.As(err, &bad) {
		t.Errorf("a short secret: %v", err)
	}
	if len(h.programs()) != 0 {
		t.Errorf("started %v", h.programs())
	}
}

func TestAnUnroutedStartStartsNoRouteProgram(t *testing.T) {
	h := newRouteFake(t, "")
	m := NewManager(Config{Host: h})
	t.Cleanup(m.Close)
	if err := m.Start(context.Background(), acct(1), Personal); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(h.programs(), Route) {
		t.Errorf("programs %v", h.programs())
	}
	for _, s := range h.specs {
		if s.ProxyPort != 0 {
			t.Errorf("%+v has a proxy", s)
		}
	}
	st, _ := m.Status(context.Background(), acct(1))
	if st[Personal].Routed {
		t.Error("reported routed")
	}
}

func TestARoutedStartGivesTheRelayChromiumsProcessGroup(t *testing.T) {
	h := newRouteFake(t, "")
	m := NewManager(Config{Host: h})
	t.Cleanup(m.Close)
	ctx := context.Background()
	if err := m.Start(ctx, acct(1), Personal, WithRoute(secretOf(7))); err != nil {
		t.Fatal(err)
	}
	if got := h.programs(); !slices.Equal(got, []Program{Route, Xvfb, Chromium, X11vnc}) {
		t.Fatalf("programs %v", got)
	}
	if h.specs[0].Route == nil || *h.specs[0].Route != [RouteSecretSize]byte(secretOf(7)) {
		t.Error("the route didn't get its secret")
	}
	port := h.specs[2].ProxyPort
	if port == 0 {
		t.Fatal("Chromium has no proxy port")
	}
	if ln, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(port)); err == nil {
		ln.Close()
		t.Error("the proxy port is free: another process could bind it")
	}
	if c, err := net.Dial("tcp4", "127.0.0.1:"+strconv.Itoa(port)); err != nil {
		t.Errorf("the held port refuses connections: %v", err)
	} else {
		c.Close()
	}
	defer func() {
		if err := m.Stop(ctx, acct(1), Personal); err != nil {
			t.Error(err)
		}
		ln, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(port))
		if err != nil {
			t.Errorf("the port is still held after the stop: %v", err)
			return
		}
		ln.Close()
	}()
	for _, i := range []int{1, 2, 3} {
		if h.specs[i].Route != nil {
			t.Errorf("%s got the secret", h.specs[i].Program)
		}
	}
	waitFor(t, "the group line", func() bool { return h.count(t, "group") == 1 })
	var chromiumPID string
	for _, l := range h.logLines(t) {
		if v, ok := strings.CutPrefix(l, "start "); ok {
			chromiumPID = v
		}
	}
	if !slices.Contains(h.logLines(t), "group "+chromiumPID) || chromiumPID == "" {
		t.Errorf("the route was told another group than Chromium's %s: %v", chromiumPID, h.logLines(t))
	}
	st, _ := m.Status(ctx, acct(1))
	if !st[Personal].Routed {
		t.Error("not reported routed")
	}
	if uid, err := m.RouteUID(ctx, acct(1)); err != nil || uid != h.uid {
		t.Errorf("uid %d, %v", uid, err)
	}
}

func TestRoutedStartFailsClosed(t *testing.T) {
	for _, mode := range []string{"exit", "noack", "badack"} {
		t.Run(mode, func(t *testing.T) {
			h := newRouteFake(t, mode)
			m := NewManager(Config{Host: h, StartTimeout: 2 * time.Second})
			t.Cleanup(m.Close)
			err := m.Start(context.Background(), acct(1), Personal, WithRoute(secretOf(1)))
			if err == nil {
				t.Fatal("the browser started")
			}
			st, _ := m.Status(context.Background(), acct(1))
			if st[Personal].Running {
				t.Error("running")
			}
			if h.count(t, "exit") != h.count(t, "start") {
				t.Errorf("Start returned with a browser still running: %v", h.logLines(t))
			}
		})
	}
	t.Run("a host that cannot route", func(t *testing.T) {
		h := &fakeHost{log: filepath.Join(t.TempDir(), "log")}
		m := NewManager(Config{Host: h})
		t.Cleanup(m.Close)
		err := m.Start(context.Background(), acct(1), Personal, WithRoute(secretOf(1)))
		if !errors.Is(err, ErrRouteUnavailable) {
			t.Fatalf("%v", err)
		}
		if _, err := os.Stat(h.log); err == nil {
			t.Error("a process started")
		}
		if _, err := m.RouteUID(context.Background(), acct(1)); !errors.Is(err, ErrRouteUnavailable) {
			t.Errorf("RouteUID: %v", err)
		}
	})
	t.Run("the local host", func(t *testing.T) {
		h := &LocalHost{Root: t.TempDir(), Bins: map[Program]string{Route: "/bin/true"}}
		if _, err := h.Start(acct(1), ProcSpec{Program: Route, Kind: Personal, Route: &[RouteSecretSize]byte{}}, nil); !errors.Is(err, ErrRouteUnavailable) {
			t.Errorf("%v", err)
		}
	})
}

func killRelay(t *testing.T, h *routeFake) {
	t.Helper()
	var pid int
	for _, l := range h.logLines(t) {
		if v, ok := strings.CutPrefix(l, "route "); ok {
			pid, _ = strconv.Atoi(v)
		}
	}
	if err := syscall.Kill(pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
}

func TestTheSessionEndsWithItsRelay(t *testing.T) {
	h := newRouteFake(t, "")
	m := NewManager(Config{Host: h})
	t.Cleanup(m.Close)
	ctx := context.Background()
	if err := m.Start(ctx, acct(1), Personal, WithRoute(secretOf(1))); err != nil {
		t.Fatal(err)
	}
	live, err := m.OpenLive(ctx, acct(1), WithRoute(secretOf(1)))
	_ = live
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("the fake has no live view: %v", err)
	}
	killRelay(t, h)
	waitFor(t, "the session to end", func() bool {
		st, _ := m.Status(ctx, acct(1))
		return !st[Personal].Running
	})
	if h.count(t, "exit") == 0 {
		if ln, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(h.specs[2].ProxyPort)); err == nil {
			ln.Close()
			t.Error("the relay's port was free while Chromium still ran")
		}
	}
	waitFor(t, "Chromium to exit", func() bool { return h.count(t, "exit") == 1 })
}

func TestRouteFingerprintAdmission(t *testing.T) {
	h := newRouteFake(t, "")
	m := NewManager(Config{Host: h})
	t.Cleanup(m.Close)
	ctx := context.Background()
	chromiums := func() int { return h.count(t, "start") }

	if err := m.Start(ctx, acct(1), Personal, WithRoute(secretOf(1))); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(ctx, acct(1), Personal, WithRoute(secretOf(1))); err != nil {
		t.Fatal(err)
	}
	if chromiums() != 1 {
		t.Fatalf("the same secret started %d browsers", chromiums())
	}
	if _, err := m.OpenLive(ctx, acct(1), WithRoute(secretOf(2))); !errors.Is(err, ErrRouteChanged) {
		t.Errorf("a live view with another secret: %v", err)
	}
	if _, err := m.OpenLive(ctx, acct(1)); !errors.Is(err, ErrRouteChanged) {
		t.Errorf("a live view with no secret: %v", err)
	}
	if _, err := m.Do(ctx, acct(1), Action{Op: OpTabs, Browser: Personal}, WithRoute(secretOf(2))); !errors.Is(err, ErrRouteChanged) {
		t.Errorf("tabs with another secret: %v", err)
	}
	if _, err := m.Do(ctx, acct(1), Action{Op: OpTabs, Browser: Personal}); !errors.Is(err, ErrRouteChanged) {
		t.Errorf("tabs with no secret: %v", err)
	}
	if chromiums() != 1 {
		t.Fatalf("a refusal started a browser: %d", chromiums())
	}

	if err := m.Start(ctx, acct(1), Personal, WithRoute(secretOf(2))); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the first browser to exit", func() bool { return h.count(t, "exit") == 1 })
	if chromiums() != 2 {
		t.Fatalf("browsers %d", chromiums())
	}

	if err := m.Start(ctx, acct(1), Personal); err != nil {
		t.Fatal(err)
	}
	st, _ := m.Status(ctx, acct(1))
	if st[Personal].Routed {
		t.Error("a start with no route kept the route")
	}
	waitFor(t, "the second browser to exit", func() bool { return h.count(t, "exit") == 2 })

	_, _ = m.Do(ctx, acct(1), Action{Op: OpOpen, Browser: Personal, URL: "https://example.com"}, WithRoute(secretOf(3)))
	st, _ = m.Status(ctx, acct(1))
	if !st[Personal].Routed {
		t.Error("an action with a secret didn't replace the direct browser")
	}
	if h.count(t, "route") != 3 {
		t.Errorf("route programs %d", h.count(t, "route"))
	}
}

func TestConcurrentRoutedStartsLeaveOneBrowser(t *testing.T) {
	h := newRouteFake(t, "")
	m := NewManager(Config{Host: h, Max: 8})
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := range 6 {
		wg.Go(func() { _ = m.Start(ctx, acct(1), Personal, WithRoute(secretOf(byte(i%2+1)))) })
	}
	wg.Wait()
	st, _ := m.Status(ctx, acct(1))
	if !st[Personal].Running && h.count(t, "start") == 0 {
		t.Fatal("nothing ran")
	}
	m.Close()
	if h.count(t, "start") != h.count(t, "exit") {
		t.Errorf("%d browsers started, %d exited: %v", h.count(t, "start"), h.count(t, "exit"), h.logLines(t))
	}
}

func serveRouteRemote(t *testing.T, m *Manager) (*Remote, string) {
	t.Helper()
	dir, err := os.MkdirTemp("", "rt")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "w.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: NewHandler(m), ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return NewRemote(sock), sock
}

func rawRequest(t *testing.T, sock, request string) string {
	t.Helper()
	conn, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.WriteString(conn, request); err != nil {
		t.Fatal(err)
	}
	res, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.Status + " " + string(b)
}

func TestTheRouteTravelsToTheWorker(t *testing.T) {
	h := newRouteFake(t, "")
	m := NewManager(Config{Host: h})
	t.Cleanup(m.Close)
	c, sock := serveRouteRemote(t, m)
	ctx := context.Background()
	account := acct(1)
	if err := c.Start(ctx, account, Personal, WithRoute(secretOf(9))); err != nil {
		t.Fatal(err)
	}
	if h.specs[0].Route == nil || *h.specs[0].Route != [RouteSecretSize]byte(secretOf(9)) {
		t.Fatal("the secret didn't arrive")
	}
	if uid, err := c.RouteUID(ctx, account); err != nil || uid != h.uid {
		t.Fatalf("uid %d, %v", uid, err)
	}
	st, err := c.Status(ctx, account)
	if err != nil || !st[Personal].Routed {
		t.Fatalf("%+v %v", st, err)
	}
	if _, err := c.OpenLive(ctx, account); !errors.Is(err, ErrRouteChanged) {
		t.Errorf("a live view with no secret: %v", err)
	}
	if _, err := c.Do(ctx, account, Action{Op: OpTabs, Browser: Personal}); !errors.Is(err, ErrRouteChanged) {
		t.Errorf("tabs with no secret: %v", err)
	}
	if err := c.Start(ctx, account, Testing, WithRoute(secretOf(9))); err == nil {
		t.Error("a routed testing browser")
	}
	var bad *BadAction
	if err := c.Start(ctx, account, Personal, WithRoute([]byte("short"))); !errors.As(err, &bad) {
		t.Errorf("a short secret: %v", err)
	}

	id := account.Identity
	head := "POST /browser/users/1/routed/start HTTP/1.1\r\nHost: x\r\nX-Taskto-Identity: " + id + "\r\nContent-Type: application/json\r\nConnection: close\r\n"
	plain := strings.Replace(head, "/routed", "", 1)
	body := `{"browser":"personal"}`
	secretHeader := "X-Taskto-Route: " + base64.StdEncoding.EncodeToString(secretOf(9)) + "\r\n"
	if got := rawRequest(t, sock, plain+secretHeader+"Content-Length: "+strconv.Itoa(len(body))+"\r\n\r\n"+body); !strings.HasPrefix(got, "400") {
		t.Errorf("a route header on the plain path: %s", got)
	}
	if got := rawRequest(t, sock, head+"Content-Length: "+strconv.Itoa(len(body))+"\r\n\r\n"+body); !strings.HasPrefix(got, "400") {
		t.Errorf("the routed path with no route header: %s", got)
	}
	if got := rawRequest(t, sock, head+"X-Taskto-Route: not-base64\r\nContent-Length: "+strconv.Itoa(len(body))+"\r\n\r\n"+body); !strings.HasPrefix(got, "400") {
		t.Errorf("a bad route header: %s", got)
	}
	if got := rawRequest(t, sock, head+"X-Taskto-Route: AAAA\r\nContent-Length: "+strconv.Itoa(len(body))+"\r\n\r\n"+body); !strings.HasPrefix(got, "400") {
		t.Errorf("a short route header: %s", got)
	}
	for _, header := range []string{"X-Taskto-Route: \r\n", "X-Taskto-Route: " + strings.Repeat("A", 43) + "=\r\nX-Taskto-Route: " + strings.Repeat("A", 43) + "=\r\n"} {
		if got := rawRequest(t, sock, head+header+"Content-Length: "+strconv.Itoa(len(body))+"\r\n\r\n"+body); !strings.HasPrefix(got, "400") {
			t.Errorf("route header %q: %s", header, got)
		}
	}
	two := body + `{"browser":"testing"}`
	if got := rawRequest(t, sock, plain+"Content-Length: "+strconv.Itoa(len(two))+"\r\n\r\n"+two); !strings.HasPrefix(got, "400") {
		t.Errorf("two JSON values: %s", got)
	}
}

func TestAWorkerWithoutRoutingSaysSoOverTheSocket(t *testing.T) {
	m := NewManager(Config{Host: &fakeHost{log: filepath.Join(t.TempDir(), "log")}})
	t.Cleanup(m.Close)
	c, _ := serveRouteRemote(t, m)
	err := c.Start(context.Background(), acct(1), Personal, WithRoute(secretOf(1)))
	if !errors.Is(err, ErrRouteUnavailable) {
		t.Errorf("%v", err)
	}
	if _, err := c.RouteUID(context.Background(), acct(1)); !errors.Is(err, ErrRouteUnavailable) {
		t.Errorf("%v", err)
	}
}

func TestAWaiterWhoseRouteWasReplacedGetsNoBrowser(t *testing.T) {
	h := newRouteFake(t, "400")
	m := NewManager(Config{Host: h, Max: 8})
	t.Cleanup(m.Close)
	ctx := context.Background()
	first := make(chan error, 1)
	go func() { first <- m.Start(ctx, acct(1), Personal, WithRoute(secretOf(1))) }()
	waitFor(t, "the first route to start", func() bool { return h.count(t, "route") == 1 })
	if err := m.Start(ctx, acct(1), Personal, WithRoute(secretOf(2))); err != nil {
		t.Fatal(err)
	}
	if err := <-first; !errors.Is(err, ErrRouteChanged) {
		t.Errorf("the first start: %v", err)
	}
	st, _ := m.Status(ctx, acct(1))
	if !st[Personal].Running || !st[Personal].Routed {
		t.Errorf("status %+v", st[Personal])
	}
}

func TestStopWaitsForABrowserThatIsAlreadyEnding(t *testing.T) {
	h := newRouteFake(t, "")
	m := NewManager(Config{Host: h})
	t.Cleanup(m.Close)
	ctx := context.Background()
	if err := m.Start(ctx, acct(1), Personal, WithRoute(secretOf(1))); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	m.endLocked(m.sessions[key{acct(1).Identity, Personal}])
	m.mu.Unlock()
	if err := m.Stop(ctx, acct(1), Personal); err != nil {
		t.Fatal(err)
	}
	if h.count(t, "exit") != 1 {
		t.Errorf("Stop returned while the browser still ran: %v", h.logLines(t))
	}
}

func TestAnOlderWorkerIsNeverAskedToRoute(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	dir, err := os.MkdirTemp("", "rt")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "w.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Method+" "+r.URL.Path)
		mu.Unlock()
		http.NotFound(w, r)
	}), ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	c := NewRemote(sock)
	ctx := context.Background()
	if err := c.Start(ctx, acct(1), Personal, WithRoute(secretOf(1))); !errors.Is(err, ErrRouteUnavailable) {
		t.Errorf("start: %v", err)
	}
	if _, err := c.Do(ctx, acct(1), Action{Op: OpTabs, Browser: Personal}, WithRoute(secretOf(1))); !errors.Is(err, ErrRouteUnavailable) {
		t.Errorf("do: %v", err)
	}
	if _, err := c.OpenLive(ctx, acct(1), WithRoute(secretOf(1))); !errors.Is(err, ErrRouteUnavailable) {
		t.Errorf("live: %v", err)
	}
	if _, err := c.RouteUID(ctx, acct(1)); !errors.Is(err, ErrRouteUnavailable) {
		t.Errorf("uid: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, r := range seen {
		if r != "GET /browser/route" {
			t.Errorf("an older worker was sent %s", r)
		}
	}
}

func TestAReplacedRouteReportsTheChangeEvenWhenItsStartFailed(t *testing.T) {
	h := newRouteFake(t, "noack-first")
	m := NewManager(Config{Host: h, StartTimeout: 8 * time.Second})
	t.Cleanup(m.Close)
	ctx := context.Background()
	first := make(chan error, 1)
	go func() { first <- m.Start(ctx, acct(1), Personal, WithRoute(secretOf(1))) }()
	waitFor(t, "the first route to start", func() bool { return h.count(t, "route") == 1 })
	if err := m.Start(ctx, acct(1), Personal, WithRoute(secretOf(2))); err != nil {
		t.Fatal(err)
	}
	if err := <-first; !errors.Is(err, ErrRouteChanged) {
		t.Errorf("the replaced start: %v", err)
	}
}

func TestAnUnsupportedRouteChangesNoBrowser(t *testing.T) {
	h := &fakeHost{log: filepath.Join(t.TempDir(), "log")}
	m := NewManager(Config{Host: h, Max: 1})
	t.Cleanup(m.Close)
	ctx := context.Background()
	if err := m.Start(ctx, acct(1), Personal); err != nil {
		t.Fatal(err)
	}
	if err := m.Start(ctx, acct(1), Personal, WithRoute(secretOf(1))); !errors.Is(err, ErrRouteUnavailable) {
		t.Fatalf("a routed start on the same person's direct browser: %v", err)
	}
	if err := m.Start(ctx, acct(2), Personal, WithRoute(secretOf(1))); !errors.Is(err, ErrRouteUnavailable) {
		t.Fatalf("a routed start at capacity: %v", err)
	}
	st, _ := m.Status(ctx, acct(1))
	if !st[Personal].Running {
		t.Error("the direct browser was stopped")
	}
	if n := strings.Count(readLog(t, h.log), "exit"); n != 0 {
		t.Errorf("%d browsers exited", n)
	}
}

func readLog(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	return string(b)
}

func TestAMalformedRouteHeaderOfFullLengthStartsNoBrowser(t *testing.T) {
	h := newRouteFake(t, "")
	m := NewManager(Config{Host: h})
	t.Cleanup(m.Close)
	_, sock := serveRouteRemote(t, m)
	body := `{"browser":"personal"}`
	padded := base64.StdEncoding.EncodeToString(secretOf(9)) + "="
	if decoded, err := base64.StdEncoding.Strict().DecodeString(padded); err == nil || len(decoded) != RouteSecretSize {
		t.Fatalf("the fixture must decode to %d bytes with an error: %d, %v", RouteSecretSize, len(decoded), err)
	}
	request := "POST /browser/users/1/routed/start HTTP/1.1\r\nHost: x\r\nX-Taskto-Identity: " + acct(1).Identity + "\r\nContent-Type: application/json\r\nConnection: close\r\nX-Taskto-Route: " + padded + "\r\nContent-Length: " + strconv.Itoa(len(body)) + "\r\n\r\n" + body
	if got := rawRequest(t, sock, request); !strings.HasPrefix(got, "400") {
		t.Errorf("a malformed route header: %s", got)
	}
	if len(h.programs()) != 0 {
		t.Errorf("started %v", h.programs())
	}
}

func TestEndingARoutedSessionClosesItsLiveViews(t *testing.T) {
	h := newRouteFake(t, "")
	h.vnc = func(c io.ReadWriteCloser) {
		_, _ = io.Copy(io.Discard, c)
		c.Close()
	}
	m := NewManager(Config{Host: h})
	t.Cleanup(m.Close)
	ctx := context.Background()
	if err := m.Start(ctx, acct(1), Personal, WithRoute(secretOf(1))); err != nil {
		t.Fatal(err)
	}
	live, err := m.OpenLive(ctx, acct(1), WithRoute(secretOf(1)))
	if err != nil {
		t.Fatal(err)
	}
	read := make(chan struct{})
	go func() {
		_, _ = live.Read(make([]byte, 1))
		close(read)
	}()
	killRelay(t, h)
	select {
	case <-read:
	case <-time.After(10 * time.Second):
		t.Fatal("the live view stayed open after its session ended")
	}
}

func TestEndingARoutedSessionCancelsAPendingLiveDial(t *testing.T) {
	h := newRouteFake(t, "")
	dialing := make(chan struct{})
	h.dial = func(ctx context.Context) (io.ReadWriteCloser, error) {
		close(dialing)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	m := NewManager(Config{Host: h})
	t.Cleanup(m.Close)
	ctx := context.Background()
	if err := m.Start(ctx, acct(1), Personal, WithRoute(secretOf(1))); err != nil {
		t.Fatal(err)
	}
	opened := make(chan error, 1)
	go func() {
		_, err := m.OpenLive(ctx, acct(1), WithRoute(secretOf(1)))
		opened <- err
	}()
	<-dialing
	killRelay(t, h)
	select {
	case err := <-opened:
		if err == nil {
			t.Error("a live view of an ended session")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the dial of an ended session was not cancelled")
	}
}

func TestARelayThatDiesDuringStartupFailsTheStart(t *testing.T) {
	h := newRouteFake(t, "")
	h.delayVNC = 800 * time.Millisecond
	h.vncAt = make(chan struct{})
	m := NewManager(Config{Host: h})
	t.Cleanup(m.Close)
	go func() {
		<-h.vncAt
		killRelay(t, h)
	}()
	err := m.Start(context.Background(), acct(1), Personal, WithRoute(secretOf(1)))
	if !errors.Is(err, errRoutedStart) {
		t.Fatalf("the browser started with its relay gone, or another error: %v", err)
	}
	h2 := newRouteFake(t, "")
	h2.delayVNC = 800 * time.Millisecond
	h2.vncAt = make(chan struct{})
	m2 := NewManager(Config{Host: h2})
	t.Cleanup(m2.Close)
	c2, _ := serveRouteRemote(t, m2)
	go func() {
		<-h2.vncAt
		killRelay(t, h2)
	}()
	if err := c2.Start(context.Background(), acct(1), Personal, WithRoute(secretOf(1))); err == nil || !strings.Contains(err.Error(), errRoutedStart.Error()) {
		t.Errorf("through the worker: %v", err)
	}
	st, _ := m.Status(context.Background(), acct(1))
	if st[Personal].Running {
		t.Error("running")
	}
}

func TestAStopDuringARoutedStartIsNotASuccess(t *testing.T) {
	h := newRouteFake(t, "")
	h.delayVNC = 800 * time.Millisecond
	h.vncAt = make(chan struct{})
	m := NewManager(Config{Host: h})
	t.Cleanup(m.Close)
	ctx := context.Background()
	type result struct {
		err   error
		clean bool
	}
	started := make(chan result, 1)
	go func() {
		err := m.Start(ctx, acct(1), Personal, WithRoute(secretOf(1)))
		started <- result{err, h.count(t, "exit") == h.count(t, "start")}
	}()
	<-h.vncAt
	go func() { _ = m.Stop(ctx, acct(1), Personal) }()
	waitFor(t, "the stop to take the session", func() bool {
		m.mu.Lock()
		defer m.mu.Unlock()
		return m.sessions[key{acct(1).Identity, Personal}] == nil
	})
	res := <-started
	if res.err == nil {
		t.Error("a start that was stopped reported success")
	}
	if !res.clean {
		t.Errorf("Start returned with a browser still running: %v", h.logLines(t))
	}
}

func TestAdmissionRefusesASessionWhoseRelayHasExited(t *testing.T) {
	h := newRouteFake(t, "")
	m := NewManager(Config{Host: h})
	t.Cleanup(m.Close)
	want, err := routeOf([]StartOption{WithRoute(secretOf(1))})
	if err != nil {
		t.Fatal(err)
	}
	exited, ready := make(chan struct{}), make(chan struct{})
	close(exited)
	close(ready)
	a := acct(1)
	k := key{a.Identity, Personal}
	s := &session{key: k, acct: a, ready: ready, ended: make(chan struct{}), gone: make(chan struct{}), lastUse: time.Now(), route: want, waits: []chan struct{}{exited}}
	m.mu.Lock()
	m.sessions[k] = s
	m.mu.Unlock()
	if _, err := m.session(context.Background(), a, Personal, true, want); !errors.Is(err, errRoutedStart) {
		t.Errorf("a session whose relay exited was admitted to a start: %v", err)
	}
	m.mu.Lock()
	m.sessions[k] = &session{key: k, acct: a, ready: ready, ended: make(chan struct{}), gone: make(chan struct{}), lastUse: time.Now(), route: want, waits: []chan struct{}{exited}}
	m.mu.Unlock()
	if _, err := m.session(context.Background(), a, Personal, false, want); !errors.Is(err, ErrNotRunning) {
		t.Errorf("a session whose relay exited was admitted to a request: %v", err)
	}
}

func TestAPausedLiveClientDoesNotKeepAnEndedSessionOpen(t *testing.T) {
	h := newRouteFake(t, "")
	var written atomic.Int64
	h.vnc = func(c io.ReadWriteCloser) {
		frame := make([]byte, 1<<10)
		for {
			n, err := c.Write(frame)
			written.Add(int64(n))
			if err != nil {
				return
			}
		}
	}
	m := NewManager(Config{Host: h})
	t.Cleanup(m.Close)
	dir, err := os.MkdirTemp("", "rt")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "w.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	handled := make(chan struct{}, 1)
	worker := NewHandler(m)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		worker.ServeHTTP(w, r)
		handled <- struct{}{}
	}), ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	if err := m.Start(context.Background(), acct(1), Personal, WithRoute(secretOf(1))); err != nil {
		t.Fatal(err)
	}
	conn, err := net.Dial("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	request := "GET /browser/users/1/routed/live HTTP/1.1\r\nHost: x\r\nX-Taskto-Identity: " + acct(1).Identity + "\r\nX-Taskto-Route: " + base64.StdEncoding.EncodeToString(secretOf(1)) + "\r\nConnection: Upgrade\r\nUpgrade: taskto-rfb\r\n\r\n"
	if _, err := io.WriteString(conn, request); err != nil {
		t.Fatal(err)
	}
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	res, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusSwitchingProtocols {
		t.Fatalf("status %d", res.StatusCode)
	}
	waitFor(t, "the bridge to block on the client that doesn't read", func() bool {
		before := written.Load()
		time.Sleep(200 * time.Millisecond)
		return before > 0 && before == written.Load()
	})
	killRelay(t, h)
	select {
	case <-handled:
	case <-time.After(10 * time.Second):
		t.Fatal("the live view's bridge outlived its session")
	}
}

func TestARoutedStartKeepsNoChromiumChildBehind(t *testing.T) {
	h := newRouteFake(t, "")
	h.child = true
	m := NewManager(Config{Host: h})
	t.Cleanup(m.Close)
	ctx := context.Background()
	if err := m.Start(ctx, acct(1), Personal, WithRoute(secretOf(1))); err != nil {
		t.Fatal(err)
	}
	var chromium int
	for _, l := range h.logLines(t) {
		if v, ok := strings.CutPrefix(l, "start "); ok {
			chromium, _ = strconv.Atoi(v)
		}
	}
	t.Cleanup(func() { _ = syscall.Kill(-chromium, syscall.SIGKILL) })
	port := h.specs[2].ProxyPort
	if err := m.Stop(ctx, acct(1), Personal); err != nil {
		t.Fatal(err)
	}
	if groupStateOf(chromium) != groupGone {
		t.Error("a process of Chromium's group outlived the session")
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		t.Fatalf("the port is held: %v", err)
	}
	ln.Close()
}

func TestARouteSetupFailureCarriesNoDetail(t *testing.T) {
	const marker = "relay-start-detail.invalid"
	h := newRouteFake(t, "")
	h.failRoute = errors.New("dial " + marker)
	m := NewManager(Config{Host: h})
	t.Cleanup(m.Close)
	err := m.Start(context.Background(), acct(1), Personal, WithRoute(secretOf(1)))
	if err == nil {
		t.Fatal("the browser started")
	}
	if strings.Contains(err.Error(), marker) {
		t.Errorf("the error carries the host's text: %v", err)
	}
	if !errors.Is(err, errRoutedStart) {
		t.Errorf("not the closed error: %v", err)
	}
}

func TestAHostErrorOfALaterRoutedStartStepCarriesNoDetail(t *testing.T) {
	const marker = "fake-host.invalid"
	h := newRouteFake(t, "")
	h.failVNC = errors.New("dial " + marker)
	m := NewManager(Config{Host: h})
	t.Cleanup(m.Close)
	c, _ := serveRouteRemote(t, m)
	for name, start := range map[string]func() error{
		"the manager": func() error {
			return m.Start(context.Background(), acct(1), Personal, WithRoute(secretOf(1)))
		},
		"the worker": func() error {
			return c.Start(context.Background(), acct(1), Personal, WithRoute(secretOf(1)))
		},
	} {
		err := start()
		if err == nil {
			t.Fatalf("%s: the browser started", name)
		}
		if strings.Contains(err.Error(), marker) {
			t.Errorf("%s: the error carries the host's text: %v", name, err)
		}
	}
}

func TestAWorkerReplacedByAnOlderOneIsNeverSentARoutedRequest(t *testing.T) {
	var mu sync.Mutex
	var seen []string
	dir, err := os.MkdirTemp("", "rt")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	sock := filepath.Join(dir, "w.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	older := http.NewServeMux()
	for _, path := range []string{"POST /browser/users/{user}/start", "POST /browser/users/{user}/do", "GET /browser/users/{user}/live"} {
		older.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			seen = append(seen, r.URL.Path)
			mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		})
	}
	older.HandleFunc("GET /browser/route", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"route":true}`)
	})
	srv := &http.Server{Handler: older, ReadHeaderTimeout: 5 * time.Second}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	c := NewRemote(sock)
	ctx := context.Background()
	if err := c.Start(ctx, acct(1), Personal, WithRoute(secretOf(1))); !errors.Is(err, ErrRouteUnavailable) {
		t.Errorf("start: %v", err)
	}
	if _, err := c.Do(ctx, acct(1), Action{Op: OpTabs, Browser: Personal}, WithRoute(secretOf(1))); !errors.Is(err, ErrRouteUnavailable) {
		t.Errorf("do: %v", err)
	}
	if _, err := c.OpenLive(ctx, acct(1), WithRoute(secretOf(1))); !errors.Is(err, ErrRouteUnavailable) {
		t.Errorf("live: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 0 {
		t.Errorf("an older worker was sent %v", seen)
	}
}
