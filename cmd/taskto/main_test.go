package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/config"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/drain"
	"taskto.ai/taskto/internal/live"
	"taskto.ai/taskto/internal/lockfile"
	"taskto.ai/taskto/internal/privcheck"
	"taskto.ai/taskto/internal/serverkey"
)

var loadWait = time.Minute

func TestTheWaitsForStartupAndForARequestOutlastAHostUnderLoad(t *testing.T) {
	if loadWait < time.Minute {
		t.Fatalf("a wait of %v for the server to start or for a request to arrive fails on a loaded host", loadWait)
	}
	for _, name := range []string{"main_test.go", "agent_test.go"} {
		file, err := parser.ParseFile(token.NewFileSet(), name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) != 1 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "After" {
				return true
			}
			if pkg, ok := sel.X.(*ast.Ident); !ok || pkg.Name != "time" {
				return true
			}
			if id, ok := call.Args[0].(*ast.Ident); ok && id.Name == "loadWait" {
				return true
			}
			if seconds := literalSeconds(call.Args[0]); seconds >= 15 {
				return true
			}
			t.Errorf("%s: a wait shorter than 15 seconds that is not loadWait", name)
			return true
		})
	}
}

func literalSeconds(e ast.Expr) int {
	product, ok := e.(*ast.BinaryExpr)
	if !ok || product.Op != token.MUL {
		return 0
	}
	unit, ok := product.Y.(*ast.SelectorExpr)
	if !ok || unit.Sel.Name != "Second" {
		return 0
	}
	if pkg, ok := unit.X.(*ast.Ident); !ok || pkg.Name != "time" {
		return 0
	}
	count, ok := product.X.(*ast.BasicLit)
	if !ok {
		return 0
	}
	n, err := strconv.Atoi(count.Value)
	if err != nil {
		return 0
	}
	return n
}

func TestRunStartsServesAndStops(t *testing.T) {
	cfg := config.Default()
	cfg.Addr = "127.0.0.1:0"
	cfg.DataDir = filepath.Join(t.TempDir(), "nested", "data")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	addrc := make(chan net.Addr, 1)
	done := make(chan error, 1)
	go func() { done <- run(ctx, cfg, func(a net.Addr) { addrc <- a }) }()

	var addr net.Addr
	select {
	case addr = <-addrc:
	case err := <-done:
		t.Fatalf("run returned before listening: %v", err)
	case <-time.After(loadWait):
		t.Fatal("run didn't start listening")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr.String()+"/healthz", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]string
	err = json.NewDecoder(resp.Body).Decode(&body)
	_ = resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK || body["database"] != "ok" || body["agent"] != "off" {
		t.Fatalf("healthz = %d %v (%v), want 200 with the database ok and the agent runtime off", resp.StatusCode, body, err)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run after cancel: %v", err)
		}
	case <-time.After(15 * time.Second):
		t.Fatal("run didn't stop after cancel")
	}

	sqlDB, err := sql.Open("sqlite", filepath.Join(cfg.DataDir, db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	defer sqlDB.Close()
	var n int
	if err := sqlDB.QueryRow(`SELECT count(*) FROM schema_migrations`).Scan(&n); err != nil || n == 0 {
		t.Fatalf("schema_migrations rows = %d (%v), want the applied migrations", n, err)
	}

	info, err := os.Stat(filepath.Join(cfg.DataDir, serverkey.FileName))
	if err != nil || info.Mode().Perm() != 0o600 || info.Size() != 32 {
		t.Fatalf("server key: %v, %v; want 32 bytes with mode 600", info, err)
	}
}

func TestRunFailsWithoutADataDirectory(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.Addr = "127.0.0.1:0"
	cfg.DataDir = file
	if err := run(context.Background(), cfg, nil); err == nil {
		t.Fatal("run started without a usable data directory")
	}
}

func TestRunShutdownJoinsRequestsInFlight(t *testing.T) {
	oldGrace, oldWrap := shutdownGrace, wrapHandler
	t.Cleanup(func() { shutdownGrace, wrapHandler = oldGrace, oldWrap })
	shutdownGrace = 100 * time.Millisecond

	started := make(chan struct{})
	var queryErr atomic.Value
	var finished atomic.Bool
	wrapHandler = func(h http.Handler, sqlDB *sql.DB, _ *live.Hub) http.Handler {
		mux := http.NewServeMux()
		mux.HandleFunc("/test-slow", func(_ http.ResponseWriter, r *http.Request) {
			close(started)
			<-r.Context().Done()
			time.Sleep(500 * time.Millisecond)
			var n int
			err := sqlDB.QueryRowContext(context.Background(), `SELECT count(*) FROM schema_migrations`).Scan(&n)
			queryErr.Store(&err)
			finished.Store(true)
		})
		mux.Handle("/", h)
		return mux
	}

	cfg := config.Default()
	cfg.Addr = "127.0.0.1:0"
	cfg.DataDir = filepath.Join(t.TempDir(), "data")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	addrc := make(chan net.Addr, 1)
	done := make(chan error, 1)
	go func() { done <- run(ctx, cfg, func(a net.Addr) { addrc <- a }) }()
	var addr net.Addr
	select {
	case addr = <-addrc:
	case err := <-done:
		t.Fatalf("run returned before listening: %v", err)
	case <-time.After(loadWait):
		t.Fatal("run didn't start listening")
	}

	go func() {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://"+addr.String()+"/test-slow", nil)
		if err != nil {
			return
		}
		if res, err := http.DefaultClient.Do(req); err == nil {
			_ = res.Body.Close()
		}
	}()
	select {
	case <-started:
	case <-time.After(loadWait):
		t.Fatal("the request never reached the handler")
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run after cancel: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("run didn't stop after cancel")
	}
	if !finished.Load() {
		t.Fatal("run returned, and so closed the database, while a request was still running")
	}
	if p, _ := queryErr.Load().(*error); p == nil || *p != nil {
		t.Fatalf("the request's query during shutdown failed: %v", p)
	}
}

func privilegedTestMachine(t *testing.T) bool {
	t.Helper()
	problems := privcheck.Process{}.Problems(context.Background())
	if len(problems) > 0 {
		t.Logf("this machine is privileged (%s): the test sets -%s", strings.Join(problems, "; "), privcheck.OverrideFlag)
	}
	return len(problems) > 0
}

func startRun(t *testing.T, cfg config.Config) (addr string, stop func() error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	addrc := make(chan net.Addr, 1)
	done := make(chan error, 1)
	go func() { done <- run(ctx, cfg, func(a net.Addr) { addrc <- a }) }()
	stop = func() error {
		cancel()
		select {
		case err := <-done:
			return err
		case <-time.After(30 * time.Second):
			t.Fatal("run didn't stop after cancel")
			return nil
		}
	}
	select {
	case a := <-addrc:
		return a.String(), stop
	case err := <-done:
		cancel()
		t.Fatalf("run returned before listening: %v", err)
	case <-time.After(loadWait):
		cancel()
		t.Fatal("run didn't start listening")
	}
	return "", nil
}

func startRunIn(t *testing.T, ctx context.Context, dir string) (net.Addr, <-chan error) {
	t.Helper()
	cfg := config.Default()
	cfg.Addr = "127.0.0.1:0"
	cfg.DataDir = dir
	addrc := make(chan net.Addr, 1)
	done := make(chan error, 1)
	go func() { done <- run(ctx, cfg, func(a net.Addr) { addrc <- a }) }()
	select {
	case addr := <-addrc:
		return addr, done
	case err := <-done:
		t.Fatalf("run returned before listening: %v", err)
	case <-time.After(loadWait):
		t.Fatal("run didn't start listening")
	}
	return nil, nil
}

func getAsync(addr net.Addr, path string) {
	go func() {
		req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, "http://"+addr.String()+path, nil)
		if err != nil {
			return
		}
		if res, err := http.DefaultClient.Do(req); err == nil {
			_ = res.Body.Close()
		}
	}()
}

func TestRunKeepsTheDataLockWhenAHandlerIsStuck(t *testing.T) {
	oldGrace, oldWait, oldWrap := shutdownGrace, handlerWait, wrapHandler
	t.Cleanup(func() { shutdownGrace, handlerWait, wrapHandler = oldGrace, oldWait, oldWrap })
	shutdownGrace, handlerWait = 50*time.Millisecond, 100*time.Millisecond

	started, release := make(chan struct{}), make(chan struct{})
	wrapHandler = func(h http.Handler, _ *sql.DB, _ *live.Hub) http.Handler {
		mux := http.NewServeMux()
		mux.HandleFunc("/test-stuck", func(http.ResponseWriter, *http.Request) {
			close(started)
			<-release
		})
		mux.Handle("/", h)
		return mux
	}
	t.Cleanup(func() {
		heldLocksMu.Lock()
		defer heldLocksMu.Unlock()
		for _, f := range heldLocks {
			_ = f.Close()
		}
		heldLocks = nil
	})
	t.Cleanup(func() { close(release) })

	dir := filepath.Join(t.TempDir(), "data")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	addr, done := startRunIn(t, ctx, dir)
	getAsync(addr, "/test-stuck")
	select {
	case <-started:
	case <-time.After(loadWait):
		t.Fatal("the request never reached the handler")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, drain.ErrBusy) {
			t.Fatalf("run = %v, want it to report the handler still running", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("run didn't return")
	}
	if f, err := lockfile.DataDir(dir); err == nil {
		_ = f.Close()
		t.Fatal("run returned with a handler still running and released the data directory's lock")
	} else if !errors.Is(err, lockfile.ErrLocked) {
		t.Fatalf("taking the lock: %v, want ErrLocked", err)
	}
}

type failingListener struct {
	net.Listener
	fail chan struct{}
	err  error
}

func (l *failingListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	select {
	case <-l.fail:
		_ = c.Close()
		return nil, l.err
	default:
		return c, nil
	}
}

func TestRunDrainsWhenTheListenerFails(t *testing.T) {
	oldGrace, oldWrap, oldListen := shutdownGrace, wrapHandler, listen
	t.Cleanup(func() { shutdownGrace, wrapHandler, listen = oldGrace, oldWrap, oldListen })
	shutdownGrace = 100 * time.Millisecond

	listenErr := errors.New("accept failed for good")
	fl := &failingListener{fail: make(chan struct{}), err: listenErr}
	listen = func(ctx context.Context, addr string) (net.Listener, error) {
		ln, err := new(net.ListenConfig).Listen(ctx, "tcp", addr)
		fl.Listener = ln
		return fl, err
	}
	started := make(chan struct{})
	var queryErr atomic.Value
	var finished atomic.Bool
	wrapHandler = func(h http.Handler, sqlDB *sql.DB, _ *live.Hub) http.Handler {
		mux := http.NewServeMux()
		mux.HandleFunc("/test-slow", func(_ http.ResponseWriter, r *http.Request) {
			close(started)
			<-r.Context().Done()
			time.Sleep(500 * time.Millisecond)
			var n int
			err := sqlDB.QueryRowContext(context.Background(), `SELECT count(*) FROM schema_migrations`).Scan(&n)
			queryErr.Store(&err)
			finished.Store(true)
		})
		mux.Handle("/", h)
		return mux
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	addr, done := startRunIn(t, ctx, filepath.Join(t.TempDir(), "data"))
	getAsync(addr, "/test-slow")
	select {
	case <-started:
	case <-time.After(loadWait):
		t.Fatal("the request never reached the handler")
	}

	close(fl.fail)
	if c, err := net.Dial("tcp", addr.String()); err == nil {
		_ = c.Close()
	}
	select {
	case err := <-done:
		if !errors.Is(err, listenErr) {
			t.Fatalf("run = %v, want the listener's error", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("run didn't stop after the listener failed")
	}
	if !finished.Load() {
		t.Fatal("run returned, and so closed the database, while a request was still running")
	}
	if p, _ := queryErr.Load().(*error); p == nil || *p != nil {
		t.Fatalf("the request's query during shutdown failed: %v", p)
	}
}

func failTheListen(t *testing.T) error {
	t.Helper()
	oldListen := listen
	t.Cleanup(func() { listen = oldListen })
	bindErr := errors.New("the address is taken")
	listen = func(context.Context, string) (net.Listener, error) { return nil, bindErr }
	return bindErr
}

func TestRunClosesTheConversationsWhenTheListenFails(t *testing.T) {
	oldClose := closeConversations
	t.Cleanup(func() { closeConversations = oldClose })
	bindErr := failTheListen(t)
	var closed atomic.Int32
	var bounded atomic.Bool
	closeConversations = func(ctx context.Context, convs *conversations.Service) error {
		closed.Add(1)
		_, hasLimit := ctx.Deadline()
		bounded.Store(hasLimit && convs != nil)
		return nil
	}

	cfg := config.Default()
	cfg.Addr = "127.0.0.1:0"
	cfg.DataDir = filepath.Join(t.TempDir(), "data")
	if err := run(context.Background(), cfg, nil); !errors.Is(err, bindErr) {
		t.Fatalf("run = %v, want the listen error", err)
	}
	if closed.Load() != 1 {
		t.Fatalf("the conversations were closed %d times on the way out of a failed listen, want once", closed.Load())
	}
	if !bounded.Load() {
		t.Fatal("the conversations' close was not given the service and a time limit")
	}
}

func TestRunKeepsTheDataLockWhenTheConversationsDoNotStop(t *testing.T) {
	oldWait, oldClose := conversationsWait, closeConversations
	t.Cleanup(func() { conversationsWait, closeConversations = oldWait, oldClose })
	conversationsWait = 50 * time.Millisecond
	closeConversations = func(ctx context.Context, _ *conversations.Service) error {
		<-ctx.Done()
		return ctx.Err()
	}
	bindErr := failTheListen(t)
	t.Cleanup(func() {
		heldLocksMu.Lock()
		defer heldLocksMu.Unlock()
		for _, f := range heldLocks {
			_ = f.Close()
		}
		heldLocks = nil
	})

	dir := filepath.Join(t.TempDir(), "data")
	cfg := config.Default()
	cfg.Addr = "127.0.0.1:0"
	cfg.DataDir = dir
	err := run(context.Background(), cfg, nil)
	if !errors.Is(err, drain.ErrBusy) || !errors.Is(err, bindErr) {
		t.Fatalf("run = %v, want the listen error and the conversations' work still running", err)
	}
	if f, lockErr := lockfile.DataDir(dir); lockErr == nil {
		_ = f.Close()
		t.Fatal("run returned with the conversations' work still running and released the data directory's lock")
	} else if !errors.Is(lockErr, lockfile.ErrLocked) {
		t.Fatalf("taking the lock: %v, want ErrLocked", lockErr)
	}
}

func TestRunEndsALiveStreamWhenItShutsDown(t *testing.T) {
	oldGrace, oldWrap := shutdownGrace, wrapHandler
	t.Cleanup(func() { shutdownGrace, wrapHandler = oldGrace, oldWrap })
	shutdownGrace = time.Minute

	subscribed, ended := make(chan struct{}), make(chan struct{})
	wrapHandler = func(h http.Handler, _ *sql.DB, hub *live.Hub) http.Handler {
		mux := http.NewServeMux()
		mux.HandleFunc("/test-live", func(w http.ResponseWriter, _ *http.Request) {
			events, _, unsubscribe, err := hub.Subscribe(context.Background(), live.Topic{Kind: "room", SpaceID: 1, Generation: 1, ResourceID: 1}, 1)
			if err != nil {
				http.Error(w, err.Error(), http.StatusServiceUnavailable)
				return
			}
			defer unsubscribe()
			w.WriteHeader(http.StatusOK)
			_ = http.NewResponseController(w).Flush()
			close(subscribed)
			for range events {
			}
			close(ended)
		})
		mux.Handle("/", h)
		return mux
	}

	cfg := config.Default()
	cfg.Addr = "127.0.0.1:0"
	cfg.DataDir = filepath.Join(t.TempDir(), "data")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	addrc := make(chan net.Addr, 1)
	done := make(chan error, 1)
	go func() { done <- run(ctx, cfg, func(a net.Addr) { addrc <- a }) }()
	var addr net.Addr
	select {
	case addr = <-addrc:
	case err := <-done:
		t.Fatalf("run returned before listening: %v", err)
	case <-time.After(loadWait):
		t.Fatal("run didn't start listening")
	}
	getAsync(addr, "/test-live")
	select {
	case <-subscribed:
	case <-time.After(loadWait):
		t.Fatal("the stream never subscribed")
	}

	cancel()
	select {
	case <-ended:
	case <-time.After(loadWait):
		t.Fatal("shutdown did not end the live stream: the hub is not registered to end its streams")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("run after cancel: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("run didn't stop after cancel")
	}
}
