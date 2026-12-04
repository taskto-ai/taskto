//go:build unix

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"taskto.ai/taskto/internal/brokercred"
	"taskto.ai/taskto/internal/oauthbroker"
	"taskto.ai/taskto/internal/oauthhandoff"
)

const brokerTestOrigin = "https://broker.example.com"

func brokerSentinel(name string) string { return "sentinel-" + name + "-value" }

func writeBrokerFile(t *testing.T, name, content string, mode os.FileMode) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
	return path
}

func brokerEnv(values map[string]string) func(string) string {
	return func(name string) string { return values[name] }
}

type brokerFiles struct{ id, secret, instances string }

const brokerInstanceSecret = "instance-secret-for-the-broker-tests"

func brokerInstancesContent() string {
	return "# issued by hand\ntest-instance " + brokercred.DigestHex(brokerInstanceSecret) + "\n"
}

func newBrokerFiles(t *testing.T) brokerFiles {
	t.Helper()
	return brokerFiles{
		id:        writeBrokerFile(t, "id", brokerSentinel("client-id")+"\n", 0o400),
		secret:    writeBrokerFile(t, "secret", brokerSentinel("client-secret")+"\n", 0o400),
		instances: writeBrokerFile(t, "instances", brokerInstancesContent(), 0o400),
	}
}

func (f brokerFiles) args(extra ...string) []string {
	return append([]string{"-origin", brokerTestOrigin, "-google-client-id-file", f.id, "-google-client-secret-file", f.secret, "-instance-tokens-file", f.instances, "-listen", "127.0.0.1:0"}, extra...)
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func TestBrokerSecretFile(t *testing.T) {
	good := writeBrokerFile(t, "good", "value-1\n", 0o400)
	if v, err := readBrokerSecretFile(good, "the file"); err != nil || v != "value-1" {
		t.Fatalf("good file: %q %v", v, err)
	}
	fifo := filepath.Join(t.TempDir(), "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	held := filepath.Join(t.TempDir(), "held")
	if err := syscall.Mkfifo(held, 0o600); err != nil {
		t.Fatal(err)
	}
	holder, err := os.OpenFile(held, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer holder.Close()
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(good, link); err != nil {
		t.Fatal(err)
	}
	if v, err := readBrokerSecretFile(link, "the file"); err != nil || v != "value-1" {
		t.Fatalf("a link to a good file: %q %v", v, err)
	}
	for name, path := range map[string]string{
		"missing":                          filepath.Join(t.TempDir(), "absent"),
		"directory":                        t.TempDir(),
		"fifo":                             fifo,
		"a fifo with a writer and no data": held,
		"group readable":                   writeBrokerFile(t, "g", "value", 0o440),
		"world readable":                   writeBrokerFile(t, "w", "value", 0o644),
		"empty":                            writeBrokerFile(t, "e", "", 0o400),
		"only a newline":                   writeBrokerFile(t, "n", "\n", 0o400),
		"too large":                        writeBrokerFile(t, "l", strings.Repeat("a", brokerSecretLimit+1), 0o400),
		"inner whitespace":                 writeBrokerFile(t, "i", "two words", 0o400),
		"a control byte":                   writeBrokerFile(t, "c", "value\x07", 0o400),
		"a second line":                    writeBrokerFile(t, "s", "value\nmore\n", 0o400),
		"carriage return":                  writeBrokerFile(t, "r", "value\r\n", 0o400),
		"non ASCII":                        writeBrokerFile(t, "u", "välue", 0o400),
	} {
		done := make(chan error, 1)
		go func() {
			_, err := readBrokerSecretFile(path, "the file")
			done <- err
		}()
		select {
		case err := <-done:
			if err == nil {
				t.Errorf("%s: accepted", name)
			} else if strings.Contains(err.Error(), "value") && name != "missing" {
				t.Errorf("%s: the message holds file content: %v", name, err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s: blocked", name)
		}
	}
	if v, err := readBrokerSecretFile(writeBrokerFile(t, "max", strings.Repeat("a", brokerSecretLimit), 0o400), "the file"); err != nil || len(v) != brokerSecretLimit {
		t.Fatalf("a file at the limit: %v", err)
	}
}

func TestBrokerFlagsNeverTakeASecretValue(t *testing.T) {
	var out syncBuffer
	_, err := parseOAuthBroker([]string{"-h"}, brokerEnv(nil), &out)
	if !errors.Is(err, flag.ErrHelp) {
		t.Fatal(err)
	}
	names := regexp.MustCompile(`(?m)^\s+-([a-z-]+)`).FindAllStringSubmatch(out.String(), -1)
	if len(names) < 6 {
		t.Fatalf("flags not listed: %q", out.String())
	}
	for _, m := range names {
		name := m[1]
		if regexp.MustCompile(`secret|key|token|password|id`).MatchString(name) && !strings.HasSuffix(name, "-file") {
			t.Errorf("flag -%s could carry a credential", name)
		}
	}
}

func TestBrokerReadsNoSecretFromTheEnvironment(t *testing.T) {
	env := brokerEnv(map[string]string{
		"TASKTO_OAUTH_BROKER_ORIGIN":               brokerTestOrigin,
		"TASKTO_OAUTH_BROKER_GOOGLE_CLIENT_SECRET": brokerSentinel("env-secret"),
		"TASKTO_OAUTH_BROKER_GOOGLE_CLIENT_ID":     brokerSentinel("env-id"),
		"GOOGLE_CLIENT_SECRET":                     brokerSentinel("env-secret"),
	})
	var out syncBuffer
	err := runOAuthBroker(context.Background(), []string{"-listen", "127.0.0.1:0"}, env, &out, nil)
	if err == nil || !strings.Contains(err.Error(), "required") {
		t.Fatalf("started without the files: %v", err)
	}
	if strings.Contains(out.String()+err.Error(), "env-") {
		t.Fatal("a value from the environment was printed")
	}
}

func TestBrokerTakesItsFilesAndSettingsFromTheEnvironment(t *testing.T) {
	f := newBrokerFiles(t)
	s, err := parseOAuthBroker(nil, brokerEnv(map[string]string{
		"TASKTO_OAUTH_BROKER_ORIGIN":                    brokerTestOrigin,
		"TASKTO_OAUTH_BROKER_GOOGLE_CLIENT_ID_FILE":     f.id,
		"TASKTO_OAUTH_BROKER_GOOGLE_CLIENT_SECRET_FILE": f.secret, "TASKTO_OAUTH_BROKER_INSTANCE_TOKENS_FILE": f.instances,
		"TASKTO_OAUTH_BROKER_LISTEN":          "0.0.0.0:9000",
		"TASKTO_OAUTH_BROKER_TRUSTED_PROXIES": "172.29.90.10",
		"TASKTO_OAUTH_BROKER_CAPACITY":        "5000",
		"TASKTO_OAUTH_BROKER_LIFETIME":        "5m",
	}), io.Discard)
	if err != nil || s.origin != brokerTestOrigin || s.idFile != f.id || s.secretFile != f.secret || s.listen != "0.0.0.0:9000" || len(s.trusted) != 1 || s.capacity != 5000 || s.lifetime != 5*time.Minute {
		t.Fatalf("%+v %v", s, err)
	}
	s, err = parseOAuthBroker([]string{"-capacity", "6000"}, brokerEnv(map[string]string{
		"TASKTO_OAUTH_BROKER_ORIGIN": brokerTestOrigin, "TASKTO_OAUTH_BROKER_GOOGLE_CLIENT_ID_FILE": f.id,
		"TASKTO_OAUTH_BROKER_GOOGLE_CLIENT_SECRET_FILE": f.secret, "TASKTO_OAUTH_BROKER_INSTANCE_TOKENS_FILE": f.instances, "TASKTO_OAUTH_BROKER_CAPACITY": "5000",
	}), io.Discard)
	if err != nil || s.capacity != 6000 {
		t.Fatalf("a flag didn't win over the environment: %+v %v", s, err)
	}
}

func TestBrokerRefusesWhatItCannotRunSafely(t *testing.T) {
	f := newBrokerFiles(t)
	for name, args := range map[string][]string{
		"no origin":                    {"-google-client-id-file", f.id, "-google-client-secret-file", f.secret, "-instance-tokens-file", f.instances},
		"no id file":                   {"-origin", brokerTestOrigin, "-google-client-secret-file", f.secret, "-instance-tokens-file", f.instances},
		"no secret file":               {"-origin", brokerTestOrigin, "-google-client-id-file", f.id, "-instance-tokens-file", f.instances},
		"no instances file":            {"-origin", brokerTestOrigin, "-google-client-id-file", f.id, "-google-client-secret-file", f.secret},
		"trusted range too wide":       f.args("-trusted-proxies", "10.0.0.0/8"),
		"all of IPv6 trusted":          f.args("-trusted-proxies", "::/0"),
		"trusted not an address":       f.args("-trusted-proxies", brokerSentinel("proxy")),
		"capacity below the allowance": f.args("-capacity", "100"),
		"capacity above the limit":     f.args("-capacity", "20001"),
		"lifetime too long":            f.args("-lifetime", "16m"),
		"lifetime zero":                f.args("-lifetime", "0s"),
		"listen without a port":        f.args("-listen", "localhost"),
		"extra argument":               f.args("extra"),
		"unknown flag":                 f.args("-google-client-secret", brokerSentinel("flag")),
	} {
		var out syncBuffer
		_, err := parseOAuthBroker(args, brokerEnv(nil), &out)
		if err == nil {
			t.Errorf("%s: accepted", name)
			continue
		}
		if strings.Contains(err.Error()+out.String(), "sentinel") {
			t.Errorf("%s: a value was printed: %v %s", name, err, out.String())
		}
	}
	for name, args := range map[string][]string{
		"origin over http":    {"-origin", "http://broker.example.com"},
		"origin with a path":  {"-origin", brokerTestOrigin + "/x"},
		"origin with a login": {"-origin", "https://user:" + brokerSentinel("pw") + "@broker.example.com"},
	} {
		var out syncBuffer
		err := runOAuthBroker(context.Background(), append(f.args(), args...), brokerEnv(nil), &out, nil)
		if err == nil || strings.Contains(err.Error()+out.String(), "sentinel") {
			t.Errorf("%s: %v %s", name, err, out.String())
		}
	}
	var out syncBuffer
	bad := writeBrokerFile(t, "open", "x", 0o644)
	err := runOAuthBroker(context.Background(), []string{"-origin", brokerTestOrigin, "-google-client-id-file", bad, "-google-client-secret-file", f.secret, "-instance-tokens-file", f.instances}, brokerEnv(nil), &out, nil)
	if err == nil || strings.Contains(err.Error(), bad) {
		t.Fatalf("a readable secret file: %v", err)
	}
}

func TestBrokerMessagesNeverEchoAValue(t *testing.T) {
	f := newBrokerFiles(t)
	for _, args := range [][]string{
		f.args("-trusted-proxies", brokerSentinel("a")),
		f.args("-listen", brokerSentinel("b")),
		f.args("-capacity", brokerSentinel("c")),
		f.args("-lifetime", brokerSentinel("d")),
		f.args("-" + brokerSentinel("e")),
		f.args("-origin", brokerSentinel("f")),
		{"-google-client-id-file", filepath.Join(t.TempDir(), brokerSentinel("g")), "-google-client-secret-file", f.secret, "-instance-tokens-file", f.instances, "-origin", brokerTestOrigin},
	} {
		var out syncBuffer
		err := runOAuthBroker(context.Background(), args, brokerEnv(nil), &out, nil)
		if err == nil {
			t.Errorf("accepted %v", args)
			continue
		}
		if strings.Contains(err.Error()+out.String(), "sentinel") {
			t.Errorf("a value was printed for %v: %v %s", args, err, out.String())
		}
	}
	env := brokerEnv(map[string]string{"TASKTO_OAUTH_BROKER_CAPACITY": brokerSentinel("h"), "TASKTO_OAUTH_BROKER_LIFETIME": brokerSentinel("i")})
	var out syncBuffer
	if _, err := parseOAuthBroker(f.args(), env, &out); err == nil || strings.Contains(err.Error(), "sentinel") {
		t.Fatalf("environment value echoed: %v", err)
	}
	env = brokerEnv(map[string]string{"TASKTO_OAUTH_BROKER_LIFETIME": brokerSentinel("j")})
	if _, err := parseOAuthBroker(f.args(), env, &out); err == nil || strings.Contains(err.Error(), "sentinel") {
		t.Fatalf("environment value echoed: %v", err)
	}
}

func TestBrokerServesAndStops(t *testing.T) {
	f := newBrokerFiles(t)
	var out syncBuffer
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	addrs := make(chan net.Addr, 1)
	done := make(chan error, 1)
	go func() {
		done <- runOAuthBroker(ctx, f.args("-trusted-proxies", "10.0.0.1"), brokerEnv(nil), &out, func(a net.Addr) { addrs <- a })
	}()
	var base string
	select {
	case a := <-addrs:
		base = "http://" + a.String()
	case err := <-done:
		t.Fatal(err)
	case <-time.After(10 * time.Second):
		t.Fatal("not listening")
	}
	if err := checkBrokerHealth(ctx, strings.TrimPrefix(base, "http://")); err != nil {
		t.Fatal(err)
	}
	anonymous, err := http.Post(base+"/start", "application/json", nil)
	if err != nil || anonymous.StatusCode != http.StatusUnauthorized {
		t.Fatalf("a start with no credential: %v %v", anonymous, err)
	}
	anonymous.Body.Close()
	req, _ := http.NewRequest(http.MethodPost, base+"/start", nil)
	req.Header.Set("Authorization", "Bearer test-instance."+brokerInstanceSecret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var started struct {
		AuthorizationURL string `json:"authorization_url"`
		Poll             string `json:"poll"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&started); err != nil || resp.StatusCode != 200 {
		t.Fatal(resp.StatusCode, err)
	}
	resp.Body.Close()
	if !strings.HasPrefix(started.AuthorizationURL, "https://accounts.google.com/o/oauth2/v2/auth?") ||
		!strings.Contains(started.AuthorizationURL, "client_id="+brokerSentinel("client-id")) ||
		!strings.Contains(started.AuthorizationURL, "redirect_uri=https%3A%2F%2Fbroker.example.com%2Fcallback") ||
		strings.Contains(started.AuthorizationURL, brokerSentinel("client-secret")) {
		t.Fatalf("authorization URL: %s", started.AuthorizationURL)
	}
	for path, want := range map[string]int{"/healthz": 200, "/other": 404, "/result": 404, "/refresh": 404} {
		r, err := http.Get(base + path)
		if err != nil || r.StatusCode != want {
			t.Errorf("GET %s: %v %v", path, r, err)
		}
		if r != nil {
			r.Body.Close()
		}
	}
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("did not stop")
	}
	logged := out.String()
	if !strings.Contains(logged, "oauth broker started") {
		t.Fatalf("no start line: %q", logged)
	}
	for _, secret := range []string{brokerSentinel("client-secret"), brokerSentinel("client-id"), brokerInstanceSecret, brokercred.DigestHex(brokerInstanceSecret), started.Poll, started.AuthorizationURL, "state="} {
		if strings.Contains(logged, secret) {
			t.Fatalf("the output holds %q: %s", secret, logged)
		}
	}
	if err := checkBrokerHealth(context.Background(), strings.TrimPrefix(base, "http://")); err == nil {
		t.Fatal("still answering after stop")
	}
}

func TestBrokerWontStartTwiceOnOneAddress(t *testing.T) {
	f := newBrokerFiles(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	addrs := make(chan net.Addr, 1)
	done := make(chan error, 1)
	go func() {
		done <- runOAuthBroker(ctx, f.args(), brokerEnv(nil), io.Discard, func(a net.Addr) { addrs <- a })
	}()
	addr := (<-addrs).String()
	args := append(f.args(), "-listen", addr)
	if err := runOAuthBroker(context.Background(), args, brokerEnv(nil), io.Discard, nil); err == nil {
		t.Fatal("a second broker took the same address")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func brokerListener(t *testing.T) net.Listener {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	return ln
}

func TestBrokerDrainsHeldRequestsOnTheSignal(t *testing.T) {
	ln := brokerListener(t)
	held, release := make(chan struct{}), make(chan struct{})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(held)
		select {
		case <-release:
			_, _ = io.WriteString(w, "finished")
		case <-r.Context().Done():
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() {
		served <- serveOAuthBroker(ctx, ln, handler, func() {}, time.Hour, 10*time.Second, slog.New(slog.NewTextHandler(io.Discard, nil)))
	}()
	type reply struct {
		body string
		err  error
	}
	replies := make(chan reply, 1)
	go func() {
		resp, err := http.Get("http://" + ln.Addr().String() + "/hold")
		if err != nil {
			replies <- reply{err: err}
			return
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		replies <- reply{string(b), err}
	}()
	<-held
	cancel()
	deadline := time.Now().Add(5 * time.Second)
	for {
		c, err := net.DialTimeout("tcp", ln.Addr().String(), 200*time.Millisecond)
		if err != nil {
			break
		}
		c.Close()
		if time.Now().After(deadline) {
			t.Fatal("the listener still takes new connections during the drain")
		}
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case err := <-served:
		t.Fatalf("returned with a request held: %v", err)
	case r := <-replies:
		t.Fatalf("the held request ended at the signal: %+v", r)
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	if r := <-replies; r.err != nil || r.body != "finished" {
		t.Fatalf("%+v", r)
	}
	if err := <-served; err != nil {
		t.Fatal(err)
	}
}

func TestBrokerClosesRequestsStillRunningWhenTheDrainEnds(t *testing.T) {
	ln := brokerListener(t)
	held := make(chan struct{})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(held)
		<-r.Context().Done()
	})
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() {
		served <- serveOAuthBroker(ctx, ln, handler, func() {}, time.Hour, 100*time.Millisecond, slog.New(slog.NewTextHandler(io.Discard, nil)))
	}()
	failed := make(chan error, 1)
	go func() {
		resp, err := http.Get("http://" + ln.Addr().String() + "/hold")
		if err == nil {
			resp.Body.Close()
		}
		failed <- err
	}()
	<-held
	cancel()
	select {
	case err := <-served:
		if err == nil {
			t.Fatal("a forced close was reported as a clean stop")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("did not return after the drain")
	}
	if err := <-failed; err == nil {
		t.Fatal("the held request was answered")
	}
}

func TestBrokerErrorLogHoldsNoRequestOrPanicText(t *testing.T) {
	ln := brokerListener(t)
	var out syncBuffer
	handler := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic(brokerSentinel("panic"))
	})
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() {
		served <- serveOAuthBroker(ctx, ln, handler, func() {}, time.Hour, 5*time.Second, slog.New(slog.NewTextHandler(&out, nil)))
	}()
	if resp, err := http.Get("http://" + ln.Addr().String() + "/x?code=" + brokerSentinel("query")); err == nil {
		resp.Body.Close()
	}
	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.WriteString(conn, "GET /\x00"+brokerSentinel("garbage")+" HTTP/1.1\r\n\r\n")
	_, _ = io.ReadAll(conn)
	conn.Close()
	cancel()
	if err := <-served; err != nil {
		t.Fatal(err)
	}
	logged := out.String()
	if !strings.Contains(logged, "the http server reported an error") {
		t.Fatalf("the server's error was not reported: %q", logged)
	}
	if strings.Contains(logged, "sentinel") {
		t.Fatalf("the log holds request or panic text: %s", logged)
	}
}

func TestBrokerSweepsExpiredHandoffsWhileIdleAndStopsWithTheServer(t *testing.T) {
	ln := brokerListener(t)
	var sweeps atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() {
		served <- serveOAuthBroker(ctx, ln, http.NotFoundHandler(), func() { sweeps.Add(1) }, 5*time.Millisecond, time.Second, slog.New(slog.NewTextHandler(io.Discard, nil)))
	}()
	deadline := time.Now().Add(5 * time.Second)
	for sweeps.Load() < 3 {
		if time.Now().After(deadline) {
			t.Fatal("no sweeps while idle")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	if err := <-served; err != nil {
		t.Fatal(err)
	}
	after := sweeps.Load()
	time.Sleep(50 * time.Millisecond)
	if sweeps.Load() != after {
		t.Fatal("swept after the server stopped")
	}
}

func TestBrokerHealth(t *testing.T) {
	serve := func(h http.HandlerFunc) string {
		s := httptest.NewServer(h)
		t.Cleanup(s.Close)
		return strings.TrimPrefix(s.URL, "http://")
	}
	ok := brokerMux(http.NotFoundHandler())
	if err := checkBrokerHealth(context.Background(), serve(ok.ServeHTTP)); err != nil {
		t.Fatalf("a healthy broker: %v", err)
	}
	previous := brokerHealthTimeout
	brokerHealthTimeout = 300 * time.Millisecond
	t.Cleanup(func() { brokerHealthTimeout = previous })
	release := make(chan struct{})
	defer close(release)
	redirected := atomic.Bool{}
	target := serve(func(w http.ResponseWriter, r *http.Request) {
		redirected.Store(true)
		_, _ = io.WriteString(w, "ok")
	})
	for name, h := range map[string]http.HandlerFunc{
		"a redirect to something that says ok": func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://"+target+"/healthz", http.StatusFound)
		},
		"another word":    func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "okay") },
		"ok and more":     func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "ok\n") },
		"an error status": func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(500); _, _ = io.WriteString(w, "ok") },
		"an endless body": func(w http.ResponseWriter, r *http.Request) {
			for i := 0; i < 1000; i++ {
				_, _ = io.WriteString(w, "okokokokokokokokokokokokokokokok")
			}
		},
		"no answer": func(w http.ResponseWriter, r *http.Request) { <-release },
	} {
		start := time.Now()
		if err := checkBrokerHealth(context.Background(), serve(h)); err == nil {
			t.Errorf("%s: reported healthy", name)
		}
		if time.Since(start) > 3*time.Second {
			t.Errorf("%s: took %v", name, time.Since(start))
		}
	}
	if redirected.Load() {
		t.Error("a redirect was followed")
	}
	closed := brokerListener(t)
	addr := closed.Addr().String()
	closed.Close()
	if err := checkBrokerHealth(context.Background(), addr); err == nil {
		t.Error("nothing listening reported healthy")
	}
}

func TestBrokerHealthClientUsesNoProxyAndFollowsNoRedirect(t *testing.T) {
	c := brokerHealthClient()
	if c.Transport.(*http.Transport).Proxy != nil {
		t.Fatal("the health client follows the environment's proxy")
	}
	if err := c.CheckRedirect(nil, nil); !errors.Is(err, http.ErrUseLastResponse) {
		t.Fatalf("redirects are followed: %v", err)
	}
}

func TestBrokerHealthNeedsNoCredentialFiles(t *testing.T) {
	s := httptest.NewServer(brokerMux(http.NotFoundHandler()))
	defer s.Close()
	env := brokerEnv(map[string]string{"TASKTO_OAUTH_BROKER_LISTEN": strings.TrimPrefix(s.URL, "http://")})
	if err := runOAuthBroker(context.Background(), []string{"-health"}, env, io.Discard, nil); err != nil {
		t.Fatal(err)
	}
}

func TestBrokerHealthAnswersForAnAnyAddressListener(t *testing.T) {
	s := httptest.NewServer(brokerMux(http.NotFoundHandler()))
	defer s.Close()
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(s.URL, "http://"))
	for _, listen := range []string{"0.0.0.0:" + port, ":" + port} {
		if err := checkBrokerHealth(context.Background(), listen); err != nil {
			t.Errorf("%s: %v", listen, err)
		}
	}
}

func TestTheBrokerReachesOnlyPublicAddressesAndNoProxy(t *testing.T) {
	p := brokerEgress()
	if p.IsAny() {
		t.Fatal("the broker's egress policy allows any address")
	}
	for _, addr := range []string{"127.0.0.1", "10.0.0.5", "192.168.1.1", "169.254.169.254", "::1", "fd00::1"} {
		if err := p.CheckAddr("oauth2.googleapis.com", netip.MustParseAddr(addr)); err == nil {
			t.Errorf("%s is reachable", addr)
		}
	}
	if err := p.CheckAddr("oauth2.googleapis.com", netip.MustParseAddr("142.250.80.1")); err != nil {
		t.Errorf("a public address is refused: %v", err)
	}
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	if p.Transport(nil).Proxy != nil {
		t.Fatal("the broker's transport follows the environment's proxy")
	}
}

func TestTheDefaultsHoldTheStartAllowanceOfOneLifetime(t *testing.T) {
	f := newBrokerFiles(t)
	s, err := parseOAuthBroker(f.args(), brokerEnv(nil), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	if oauthbroker.MinCapacity(s.lifetime) > s.capacity {
		t.Fatalf("the defaults hold fewer handoffs (%d) than the start allowance over a lifetime (%d)", s.capacity, oauthbroker.MinCapacity(s.lifetime))
	}
}

func TestAFlagReplacesAMalformedEnvironmentValue(t *testing.T) {
	f := newBrokerFiles(t)
	bad := brokerEnv(map[string]string{"TASKTO_OAUTH_BROKER_CAPACITY": "many", "TASKTO_OAUTH_BROKER_LIFETIME": "long"})
	s, err := parseOAuthBroker(f.args("-capacity", "5000", "-lifetime", "5m"), bad, io.Discard)
	if err != nil || s.capacity != 5000 || s.lifetime != 5*time.Minute {
		t.Fatalf("flags did not replace the environment: %+v %v", s, err)
	}
	if _, err := parseOAuthBroker(f.args("-lifetime", "5m"), bad, io.Discard); err == nil {
		t.Fatal("a malformed capacity in the environment was accepted with no flag for it")
	}
	if _, err := parseOAuthBroker(f.args("-capacity", "5000"), bad, io.Discard); err == nil {
		t.Fatal("a malformed lifetime in the environment was accepted with no flag for it")
	}
	if _, err := parseOAuthBroker([]string{"-health"}, bad, io.Discard); err != nil {
		t.Fatalf("-health stopped on settings it doesn't use: %v", err)
	}
}

func TestAMappedTrustedPrefixIsTreatedAsIPv4(t *testing.T) {
	f := newBrokerFiles(t)
	s, err := parseOAuthBroker(f.args("-trusted-proxies", "::ffff:10.0.0.0/120,::ffff:172.29.90.10"), brokerEnv(nil), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	want := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/24"), netip.MustParsePrefix("172.29.90.10/32")}
	if len(s.trusted) != 2 || s.trusted[0] != want[0] || s.trusted[1] != want[1] {
		t.Fatalf("trusted: %v", s.trusted)
	}
	store, err := oauthhandoff.New(5000, 10*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	google, err := oauthbroker.NewGoogle(brokerTestOrigin, "id", "secret", brokerEgress())
	if err != nil {
		t.Fatal(err)
	}
	instances, err := oauthbroker.ParseInstances([]byte(brokerInstancesContent()))
	if err != nil {
		t.Fatal(err)
	}
	h := oauthbroker.NewWithOptions(store, google, oauthbroker.Options{TrustedProxies: s.trusted, Instances: instances})
	for i := 0; i < 40; i++ {
		r := httptest.NewRequest("POST", "/start", nil)
		r.Header.Set("Authorization", "Bearer test-instance."+brokerInstanceSecret)
		r.RemoteAddr = "172.29.90.10:1"
		r.Header.Set("X-Forwarded-For", fmt.Sprintf("203.0.113.%d", i+1))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != 200 {
			t.Fatalf("client %d behind a listed mapped proxy shared the proxy's bucket: %d", i, w.Code)
		}
	}
	for _, wide := range []string{"::ffff:10.0.0.0/104", "::ffff:10.0.0.0/95", "::ffff:10.0.0.0/64", "::ffff:0.0.0.0/80"} {
		if _, err := parseOAuthBroker(f.args("-trusted-proxies", wide), brokerEnv(nil), io.Discard); err == nil {
			t.Fatalf("a mapped prefix that trusts more than a /24 was accepted: %s", wide)
		}
	}
}

func TestBrokerHelpAndUsageNeverPrintEnvironmentValues(t *testing.T) {
	f := newBrokerFiles(t)
	env := brokerEnv(map[string]string{
		"TASKTO_OAUTH_BROKER_ORIGIN":                    "https://" + brokerSentinel("origin"),
		"TASKTO_OAUTH_BROKER_GOOGLE_CLIENT_ID_FILE":     "/" + brokerSentinel("idfile"),
		"TASKTO_OAUTH_BROKER_GOOGLE_CLIENT_SECRET_FILE": "/" + brokerSentinel("secretfile"),
		"TASKTO_OAUTH_BROKER_TRUSTED_PROXIES":           brokerSentinel("proxies"),
		"TASKTO_OAUTH_BROKER_LISTEN":                    brokerSentinel("listen"),
		"TASKTO_OAUTH_BROKER_CAPACITY":                  brokerSentinel("capacity"),
		"TASKTO_OAUTH_BROKER_LIFETIME":                  brokerSentinel("lifetime"),
	})
	for name, args := range map[string][]string{
		"help":                {"-h"},
		"positional argument": f.args("extra"),
		"unknown flag":        {"-" + brokerSentinel("flag")},
	} {
		var out syncBuffer
		err := runOAuthBroker(context.Background(), args, env, &out, nil)
		if err == nil && name != "help" {
			t.Errorf("%s: accepted", name)
		}
		if strings.Contains(fmt.Sprint(err)+out.String(), "sentinel") {
			t.Errorf("%s: an environment value was printed: %v %s", name, err, out.String())
		}
		if name != "unknown flag" && !strings.Contains(out.String(), "-origin") {
			t.Errorf("%s: no usage printed: %s", name, out.String())
		}
	}
}

func TestBrokerFlagsOverrideAndFallBackToTheEnvironment(t *testing.T) {
	f := newBrokerFiles(t)
	env := brokerEnv(map[string]string{
		"TASKTO_OAUTH_BROKER_ORIGIN":                    "https://env.example.com",
		"TASKTO_OAUTH_BROKER_GOOGLE_CLIENT_ID_FILE":     f.id,
		"TASKTO_OAUTH_BROKER_GOOGLE_CLIENT_SECRET_FILE": f.secret, "TASKTO_OAUTH_BROKER_INSTANCE_TOKENS_FILE": f.instances,
		"TASKTO_OAUTH_BROKER_LISTEN":          "127.0.0.1:9",
		"TASKTO_OAUTH_BROKER_TRUSTED_PROXIES": "172.30.0.2",
	})
	var out syncBuffer
	s, err := parseOAuthBroker(nil, env, &out)
	if err != nil || s.origin != "https://env.example.com" || s.idFile != f.id || s.secretFile != f.secret || s.listen != "127.0.0.1:9" || len(s.trusted) != 1 {
		t.Fatalf("environment not used: %+v %v", s, err)
	}
	s, err = parseOAuthBroker([]string{"-origin", brokerTestOrigin, "-listen", "127.0.0.1:10", "-trusted-proxies", "172.30.0.3"}, env, &out)
	if err != nil || s.origin != brokerTestOrigin || s.listen != "127.0.0.1:10" || s.trusted[0].Addr().String() != "172.30.0.3" {
		t.Fatalf("flags don't win: %+v %v", s, err)
	}
}

func TestBrokerHealthAnswersForAScopedIPv6ListenAddress(t *testing.T) {
	ln, err := net.Listen("tcp", "[::1]:0")
	if err != nil {
		t.Skip("no IPv6 loopback")
	}
	s := httptest.NewUnstartedServer(brokerMux(http.NotFoundHandler()))
	s.Listener.Close()
	s.Listener = ln
	s.Start()
	defer s.Close()
	zone := ""
	ifaces, _ := net.Interfaces()
	for _, i := range ifaces {
		if i.Flags&net.FlagLoopback != 0 {
			zone = i.Name
			break
		}
	}
	if zone == "" {
		t.Skip("no loopback interface")
	}
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	if err := checkBrokerHealth(context.Background(), "[::1%"+zone+"]:"+port); err != nil {
		t.Fatalf("a scoped address that the listener accepts failed the health check: %v", err)
	}
}

func TestTheCommandGivesTheServerTheStoreItsSweepEmpties(t *testing.T) {
	now := time.Now()
	var store *oauthhandoff.Store
	newBrokerStore = func(capacity int, lifetime time.Duration) (*oauthhandoff.Store, error) {
		s, err := oauthhandoff.NewWithClock(capacity, lifetime, func() time.Time { return now })
		store = s
		return s, err
	}
	var handler http.Handler
	var sweep func()
	serveBroker = func(_ context.Context, ln net.Listener, h http.Handler, s func(), _, _ time.Duration, _ *slog.Logger) error {
		handler, sweep = h, s
		return nil
	}
	t.Cleanup(func() {
		newBrokerStore = oauthhandoff.New
		serveBroker = serveOAuthBroker
	})
	f := newBrokerFiles(t)
	if err := runOAuthBroker(context.Background(), f.args("-lifetime", "1m"), brokerEnv(nil), io.Discard, nil); err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequest("POST", "/start", nil)
	r.RemoteAddr = "192.0.2.1:1"
	r.Header.Set("Authorization", "Bearer test-instance."+brokerInstanceSecret)
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	if w.Code != 200 || store.Len() != 1 {
		t.Fatalf("start: %d, %d held", w.Code, store.Len())
	}
	now = now.Add(2 * time.Minute)
	sweep()
	if store.Len() != 0 {
		t.Fatal("the sweep the command hands the server leaves an expired handoff in the store")
	}
}

func TestBrokerWontStartOnABadInstanceTokensFile(t *testing.T) {
	f := newBrokerFiles(t)
	sentinel := brokerSentinel("line")
	var long strings.Builder
	for n := 0; n < 120; n++ {
		fmt.Fprintf(&long, "# %s\ninst-%d %s\n", strings.Repeat("c", 50), n, brokercred.DigestHex(fmt.Sprint("secret-", n)))
	}
	if long.Len() <= brokerSecretLimit {
		t.Fatal("the long file must be over the Google files' limit")
	}
	valid := writeBrokerFile(t, "long", long.String(), 0o400)
	started := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- runOAuthBroker(ctx, f.args("-instance-tokens-file", valid), brokerEnv(nil), io.Discard, func(net.Addr) { close(started) })
	}()
	select {
	case <-started:
	case err := <-done:
		t.Fatalf("a valid multi-line file over 4 KiB was refused: %v", err)
	case <-time.After(10 * time.Second):
		t.Fatal("not listening")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("a broker with a valid long file didn't stop cleanly: %v", err)
	}
	good := "alpha " + brokercred.DigestHex("x") + "\n"
	for name, tc := range map[string]struct {
		content string
		mode    os.FileMode
		says    string
	}{
		"readable by others":      {good, 0o644, ""},
		"empty":                   {"", 0o400, ""},
		"bad tail after a prefix": {good + sentinel + "\n", 0o400, ""},
		"overlong tail":           {good + "beta " + strings.Repeat("f", 5000) + "\n", 0o400, ""},
		"not ASCII":               {good + "# \xc3\xa9\n", 0o400, ""},
		"over the size limit":     {good + strings.Repeat("# x\n", brokerInstancesLimit/4+1), 0o400, "is over"},
	} {
		path := writeBrokerFile(t, "bad", tc.content, tc.mode)
		var out syncBuffer
		listening := false
		ctx, stop := context.WithCancel(context.Background())
		err := runOAuthBroker(ctx, f.args("-instance-tokens-file", path), brokerEnv(nil), &out, func(net.Addr) {
			listening = true
			stop()
		})
		stop()
		if err == nil || listening {
			t.Errorf("%s: the broker started (%v)", name, err)
			continue
		}
		if !strings.Contains(err.Error(), tc.says) {
			t.Errorf("%s: the refusal is %q, want it to say %q", name, err, tc.says)
		}
		if strings.Contains(err.Error()+out.String(), sentinel) || strings.Contains(err.Error(), path) {
			t.Errorf("%s: the message repeats the file's content or path: %v", name, err)
		}
	}
	for name, path := range map[string]string{"missing": filepath.Join(t.TempDir(), "none"), "a directory": t.TempDir()} {
		if err := runOAuthBroker(context.Background(), f.args("-instance-tokens-file", path), brokerEnv(nil), io.Discard, nil); err == nil {
			t.Errorf("%s: the broker started", name)
		}
	}
}
