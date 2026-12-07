package main

import (
	"context"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/drain"
	"taskto.ai/taskto/internal/nodes"
	"taskto.ai/taskto/internal/serverkey"
)

func TestTheHomeSocketIsBesideTheProxySocketOnlyWhenEverythingItNeedsIsOn(t *testing.T) {
	on := config.Config{Browser: true, PairedComputers: true, CLIWorkers: "container", CLIProxyListen: "unix:/run/taskto-cli/proxy/proxy.sock"}
	if got := homeSocketPath(on); got != "/run/taskto-cli/proxy/home.sock" {
		t.Fatalf("path %q", got)
	}
	for name, change := range map[string]func(*config.Config){
		"no browser":            func(c *config.Config) { c.Browser = false },
		"no paired computers":   func(c *config.Config) { c.PairedComputers = false },
		"local workers":         func(c *config.Config) { c.CLIWorkers = "local" },
		"no workers":            func(c *config.Config) { c.CLIWorkers = "" },
		"a proxy on a TCP port": func(c *config.Config) { c.CLIProxyListen = "127.0.0.1:8081" },
		"no proxy":              func(c *config.Config) { c.CLIProxyListen = "" },
	} {
		cfg := on
		change(&cfg)
		if got := homeSocketPath(cfg); got != "" {
			t.Errorf("%s: %q", name, got)
		}
	}
}

func pairedService(t *testing.T) *nodes.Service {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	d, err := db.Open(ctx, filepath.Join(dir, db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if _, err := dbtest.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	key, err := serverkey.Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	svc := nodes.New(d, key)
	t.Cleanup(func() { _ = svc.Close() })
	return svc
}

func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "hs")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0o711); err != nil {
		t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		t.Fatal(err)
	}
	return real
}

type homeLoop struct {
	cancel  context.CancelFunc
	tracker *drain.Tracker
	done    chan struct{}
}

func startHomeLoop(t *testing.T, path string) *homeLoop {
	t.Helper()
	old := homeSocketRetry
	homeSocketRetry = 10 * time.Millisecond
	t.Cleanup(func() { homeSocketRetry = old })
	ctx, cancel := context.WithCancel(context.Background())
	l := &homeLoop{cancel: cancel, tracker: drain.New(), done: make(chan struct{})}
	svc := pairedService(t)
	go func() {
		defer close(l.done)
		serveHomeSocket(ctx, path, svc, l.tracker)
	}()
	t.Cleanup(func() { cancel(); l.tracker.Stop(); <-l.done })
	return l
}

func dialsWithin(path string, wait time.Duration) (net.Conn, bool) {
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		if c, err := net.Dial("unix", path); err == nil {
			return c, true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return nil, false
}

func TestTheHomeSocketWaitsForTheWorkerToMakeItsDirectoryAndListensOnceItExists(t *testing.T) {
	base := shortDir(t)
	dir := filepath.Join(base, "proxy")
	path := filepath.Join(dir, "home.sock")
	startHomeLoop(t, path)
	time.Sleep(60 * time.Millisecond)
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("a socket before the directory: %v", err)
	}
	madeDir(t, dir)
	c, ok := dialsWithin(path, 5*time.Second)
	if !ok {
		t.Fatal("the socket never appeared")
	}
	_ = c.Close()
}

func TestTheHomeSocketListensAtOnceWhenTheDirectoryIsThere(t *testing.T) {
	dir := filepath.Join(shortDir(t), "proxy")
	madeDir(t, dir)
	startHomeLoop(t, filepath.Join(dir, "home.sock"))
	c, ok := dialsWithin(filepath.Join(dir, "home.sock"), 5*time.Second)
	if !ok {
		t.Fatal("the socket never appeared")
	}
	_ = c.Close()
}

func TestShuttingDownEndsTheHomeSocketItsConnectionsAndTheLoop(t *testing.T) {
	dir := filepath.Join(shortDir(t), "proxy")
	madeDir(t, dir)
	path := filepath.Join(dir, "home.sock")
	l := startHomeLoop(t, path)
	var half []net.Conn
	for range 3 {
		c, ok := dialsWithin(path, 5*time.Second)
		if !ok {
			t.Fatal("no connection")
		}
		if _, err := c.Write([]byte("TTH")); err != nil {
			t.Fatal(err)
		}
		half = append(half, c)
	}
	l.tracker.Stop()
	if err := l.tracker.Wait(5 * time.Second); err != nil {
		t.Fatalf("the drain: %v", err)
	}
	select {
	case <-l.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the loop kept running")
	}
	var wg sync.WaitGroup
	for _, c := range half {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
			if _, err := c.Read(make([]byte, 1)); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
				t.Errorf("a half-open connection survived the shutdown: %v", err)
			}
		}()
	}
	wg.Wait()
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the socket file stayed: %v", err)
	}
}

func TestTheHomeSocketLoopStopsWhileItWaitsForTheDirectory(t *testing.T) {
	l := startHomeLoop(t, filepath.Join(shortDir(t), "never", "home.sock"))
	l.cancel()
	select {
	case <-l.done:
	case <-time.After(5 * time.Second):
		t.Fatal("the loop kept waiting")
	}
}

func madeDir(t *testing.T, dir string) {
	t.Helper()
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o711); err != nil {
		t.Fatal(err)
	}
}

func TestTheWorkersControlSocketCannotTakeTheHomeConnectionsPlace(t *testing.T) {
	for _, control := range []string{"/run/taskto-cli/proxy/home.sock", "/run/taskto-cli/proxy/./home.sock", "/run/taskto-cli/other/../proxy/home.sock"} {
		if err := checkWorkerSockets(control, "/run/taskto-cli/proxy/proxy.sock"); err == nil {
			t.Errorf("%s: the control socket was accepted in the home connection's place", control)
		}
	}
	for _, ok := range [][2]string{
		{"/run/taskto-cli/worker.sock", "/run/taskto-cli/proxy/proxy.sock"},
		{"/run/taskto-cli/proxy/home.sock", ""},
		{"/run/taskto-cli/other/home.sock", "/run/taskto-cli/proxy/proxy.sock"},
	} {
		if err := checkWorkerSockets(ok[0], ok[1]); err != nil {
			t.Errorf("%v: %v", ok, err)
		}
	}
}

func TestAControlSocketReachedThroughALinkToTheProxyDirectoryCannotTakeTheHomeConnectionsPlace(t *testing.T) {
	dir := shortDir(t)
	real := filepath.Join(dir, "proxy")
	madeDir(t, real)
	alias := filepath.Join(dir, "alias")
	if err := os.Symlink(real, alias); err != nil {
		t.Fatal(err)
	}
	deep := filepath.Join(real, "child")
	madeDir(t, deep)
	deepAlias := filepath.Join(dir, "deep-alias")
	if err := os.Symlink(deep, deepAlias); err != nil {
		t.Fatal(err)
	}
	proxy := filepath.Join(real, "proxy.sock")
	t.Chdir(dir)
	for name, tc := range map[string][2]string{
		"through a link":                       {alias + "/home.sock", proxy},
		"a relative control socket":            {"proxy/home.sock", proxy},
		"a relative proxy socket":              {filepath.Join(real, "home.sock"), "proxy/proxy.sock"},
		"a link followed by a dot dot":         {deepAlias + "/../home.sock", proxy},
		"a link followed by a dot dot, proxy":  {filepath.Join(real, "home.sock"), deepAlias + "/../proxy.sock"},
		"a control socket in the same spelled": {real + "/./home.sock", proxy},
	} {
		if err := checkWorkerSockets(tc[0], tc[1]); err == nil {
			t.Errorf("%s: the control socket was accepted at the home connection's place", name)
		}
	}
	for name, tc := range map[string][2]string{
		"another name through the link": {alias + "/worker.sock", proxy},
		"another directory":             {"worker.sock", proxy},
		"a link then another directory": {deepAlias + "/worker.sock", proxy},
	} {
		if err := checkWorkerSockets(tc[0], tc[1]); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestStoppingTheServerEndsAHalfOpenHomeConnectionWhileARequestIsStillInItsGrace(t *testing.T) {
	dir := filepath.Join(shortDir(t), "proxy")
	madeDir(t, dir)
	path := filepath.Join(dir, "home.sock")
	inflight := drain.New()
	svc := pairedService(t)
	old := homeSocketRetry
	homeSocketRetry = 10 * time.Millisecond
	t.Cleanup(func() { homeSocketRetry = old })
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	loop := make(chan struct{})
	go func() {
		defer close(loop)
		serveHomeSocket(ctx, path, svc, inflight)
	}()
	half, ok := dialsWithin(path, 5*time.Second)
	if !ok {
		t.Fatal("no connection")
	}
	if _, err := half.Write([]byte("TTH")); err != nil {
		t.Fatal(err)
	}

	admitted, release := make(chan struct{}), make(chan struct{})
	srv := &http.Server{ReadHeaderTimeout: time.Second, Handler: inflight.Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(admitted)
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()
	go func() {
		if res, err := http.Get("http://" + ln.Addr().String()); err == nil {
			_ = res.Body.Close()
		}
	}()
	<-admitted

	const grace, wait = 30 * time.Second, 30 * time.Second
	stopped := make(chan [2]error, 1)
	go func() {
		serverErr, computersErr := stopServing(inflight, srv, svc, grace, wait)
		stopped <- [2]error{serverErr, computersErr}
	}()
	_ = half.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, readErr := half.Read(make([]byte, 1))
	select {
	case <-stopped:
		t.Fatal("the shutdown was already over, so the request wasn't in its grace")
	default:
	}
	if readErr == nil || errors.Is(readErr, os.ErrDeadlineExceeded) {
		t.Fatalf("the half-open connection stayed open while a request was in its grace: %v", readErr)
	}
	close(release)
	if errs := <-stopped; errs[0] != nil || errs[1] != nil {
		t.Fatalf("stopping: %v %v", errs[0], errs[1])
	}
	select {
	case <-loop:
	case <-time.After(5 * time.Second):
		t.Fatal("the home socket's loop kept running")
	}
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the socket stayed: %v", err)
	}
}

func TestARunThatFailsToListenLeavesNoHomeSocketLoopBehindWhateverTheDirectory(t *testing.T) {
	for name, prepare := range map[string]func(dir string){
		"the directory is missing": func(string) {},
		"the directory is there":   func(dir string) { madeDir(t, dir) },
	} {
		t.Run(name, func(t *testing.T) {
			bindErr := failTheListen(t)
			dir := filepath.Join(shortDir(t), "proxy")
			prepare(dir)
			cfg := config.Default()
			cfg.Addr = "127.0.0.1:0"
			cfg.DataDir = filepath.Join(t.TempDir(), "data")
			cfg.PairedComputers = true
			cfg.Browser = true
			cfg.CLIWorkers = "container"
			cfg.CLIWorkerSocket = filepath.Join(shortDir(t), "worker.sock")
			cfg.CLIProxyListen = "unix:" + filepath.Join(dir, "proxy.sock")
			cfg.CLIProxyURL = "http://127.0.0.1:8081"
			done := make(chan error, 1)
			go func() { done <- run(context.Background(), cfg, nil) }()
			select {
			case err := <-done:
				if !errors.Is(err, bindErr) {
					t.Fatalf("run = %v, want the listen error", err)
				}
			case <-time.After(20 * time.Second):
				t.Fatal("run kept waiting after the listen failed")
			}
			if _, err := os.Lstat(filepath.Join(dir, "home.sock")); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("a home socket was left: %v", err)
			}
		})
	}
}

func runWithHomeSocket(t *testing.T, switches func(*config.Config)) (path string, stop func()) {
	t.Helper()
	dir := filepath.Join(shortDir(t), "proxy")
	madeDir(t, dir)
	cfg := config.Default()
	cfg.Addr = "127.0.0.1:0"
	cfg.DataDir = filepath.Join(t.TempDir(), "data")
	cfg.Browser = true
	cfg.PairedComputers = true
	cfg.CLIWorkers = "container"
	cfg.CLIWorkerSocket = filepath.Join(shortDir(t), "worker.sock")
	cfg.CLIProxyListen = "unix:" + filepath.Join(dir, "proxy.sock")
	cfg.CLIProxyURL = "http://127.0.0.1:8081"
	switches(&cfg)
	ctx, cancel := context.WithCancel(context.Background())
	listening, done := make(chan struct{}), make(chan error, 1)
	go func() { done <- run(ctx, cfg, func(net.Addr) { close(listening) }) }()
	select {
	case <-listening:
	case err := <-done:
		t.Fatalf("run returned before listening: %v", err)
	case <-time.After(20 * time.Second):
		t.Fatal("run didn't start")
	}
	return filepath.Join(dir, "home.sock"), func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Errorf("run: %v", err)
			}
		case <-time.After(20 * time.Second):
			t.Fatal("run didn't stop")
		}
	}
}

func TestARunServesTheHomeSocketOnlyWithPairedComputersAndTheBrowserOn(t *testing.T) {
	path, stop := runWithHomeSocket(t, func(*config.Config) {})
	c, ok := dialsWithin(path, 5*time.Second)
	if !ok {
		stop()
		t.Fatal("the socket never appeared")
	}
	_ = c.Close()
	stop()
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the socket stayed after the run ended: %v", err)
	}
	for name, off := range map[string]func(*config.Config){
		"no paired computers": func(c *config.Config) { c.PairedComputers = false },
		"no browser":          func(c *config.Config) { c.Browser = false },
	} {
		t.Run(name, func(t *testing.T) {
			path, stop := runWithHomeSocket(t, off)
			defer stop()
			if c, ok := dialsWithin(path, 500*time.Millisecond); ok {
				_ = c.Close()
				t.Fatal("a socket was served")
			}
			if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("a socket was made: %v", err)
			}
		})
	}
}
