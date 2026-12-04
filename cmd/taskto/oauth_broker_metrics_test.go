//go:build unix

package main

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func freeBrokerAddress(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

type runningBroker struct {
	base   string
	cancel context.CancelFunc
	done   chan error
	out    *syncBuffer
}

func startBroker(t *testing.T, extra ...string) *runningBroker {
	t.Helper()
	f := newBrokerFiles(t)
	b := &runningBroker{done: make(chan error, 1), out: &syncBuffer{}}
	var ctx context.Context
	ctx, b.cancel = context.WithCancel(context.Background())
	t.Cleanup(b.cancel)
	addrs := make(chan net.Addr, 1)
	go func() {
		b.done <- runOAuthBroker(ctx, f.args(extra...), brokerEnv(nil), b.out, func(a net.Addr) { addrs <- a })
	}()
	select {
	case a := <-addrs:
		b.base = "http://" + a.String()
	case err := <-b.done:
		t.Fatal(err)
	case <-time.After(10 * time.Second):
		t.Fatal("not listening")
	}
	return b
}

func (b *runningBroker) stop(t *testing.T) {
	t.Helper()
	b.cancel()
	select {
	case err := <-b.done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("did not stop")
	}
}

func httpDo(t *testing.T, method, url string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

func TestBrokerServesItsCountersOnTheirOwnListenerAndNotOnThePublicOne(t *testing.T) {
	metrics := freeBrokerAddress(t)
	b := startBroker(t, "-metrics-listen", metrics)
	for i := 0; i < 31; i++ {
		req, _ := http.NewRequest(http.MethodPost, b.base+"/start", nil)
		req.Header.Set("Authorization", "Bearer test-instance."+brokerInstanceSecret)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if i == 30 && resp.StatusCode != http.StatusTooManyRequests {
			t.Fatalf("the 31st start: %d", resp.StatusCode)
		}
	}
	if resp, err := http.Post(b.base+"/start", "application/json", nil); err != nil || resp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("a start with no credential: %v %v", resp, err)
	} else {
		resp.Body.Close()
	}
	code, body := httpDo(t, "GET", "http://"+metrics+"/metrics")
	if code != 200 || !strings.Contains(body, `taskto_oauth_broker_refusals_total{route="start",reason="unauthorized",status="401"} 1`+"\n") || !strings.Contains(body, `taskto_oauth_broker_refusals_total{route="start",reason="limited_address",status="429"} 1`+"\n") {
		t.Fatalf("metrics: %d\n%s", code, body)
	}
	if code, _ := httpDo(t, "GET", b.base+"/metrics"); code != http.StatusNotFound {
		t.Fatalf("/metrics on the public listener: %d", code)
	}
	if code, _ := httpDo(t, "POST", "http://"+metrics+"/metrics"); code != http.StatusMethodNotAllowed {
		t.Fatalf("POST /metrics: %d", code)
	}
	for _, path := range []string{"/", "/healthz", "/start", "/metrics/x"} {
		if code, _ := httpDo(t, "GET", "http://"+metrics+path); code != http.StatusNotFound {
			t.Fatalf("GET %s on the metrics listener: %d", path, code)
		}
	}
	if status := rawStatusLine(t, metrics, "OPTIONS * HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n\r\n"); !strings.HasPrefix(status, "HTTP/1.1 404 ") {
		t.Fatalf("OPTIONS * on the metrics listener: %q", status)
	}
	b.stop(t)
	if _, err := net.DialTimeout("tcp", metrics, time.Second); err == nil {
		t.Fatal("the metrics listener still answers after stop")
	}
}

func rawStatusLine(t *testing.T, address, request string) string {
	t.Helper()
	conn, err := net.DialTimeout("tcp", address, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := io.WriteString(conn, request); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(conn).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	return line
}

type recordingListen struct {
	addresses []string
}

func (r *recordingListen) install(t *testing.T) {
	t.Helper()
	previous := listenBroker
	listenBroker = func(ctx context.Context, address string) (net.Listener, error) {
		r.addresses = append(r.addresses, address)
		return previous(ctx, address)
	}
	t.Cleanup(func() { listenBroker = previous })
}

func TestBrokerOpensNoSecondListenerUnlessAskedTo(t *testing.T) {
	var without recordingListen
	without.install(t)
	b := startBroker(t)
	b.stop(t)
	if len(without.addresses) != 1 {
		t.Fatalf("listened on %d addresses without -metrics-listen: %v", len(without.addresses), without.addresses)
	}

	var with recordingListen
	with.install(t)
	metrics := freeBrokerAddress(t)
	b = startBroker(t, "-metrics-listen", metrics)
	b.stop(t)
	if len(with.addresses) != 2 || with.addresses[1] != metrics {
		t.Fatalf("listened on %v with -metrics-listen %s", with.addresses, metrics)
	}
}

func TestBrokerServesNoCountersUnlessAskedTo(t *testing.T) {
	s, err := parseOAuthBroker(newBrokerFiles(t).args(), brokerEnv(nil), io.Discard)
	if err != nil || s.metricsListen != "" {
		t.Fatalf("metrics listen %q, %v", s.metricsListen, err)
	}
}

func TestBrokerMetricsAddressComesFromTheFlagOrTheEnvironmentAndMustDifferFromTheMainOne(t *testing.T) {
	f := newBrokerFiles(t)
	env := brokerEnv(map[string]string{"TASKTO_OAUTH_BROKER_METRICS_LISTEN": "127.0.0.1:9190"})
	s, err := parseOAuthBroker(f.args(), env, io.Discard)
	if err != nil || s.metricsListen != "127.0.0.1:9190" {
		t.Fatalf("from the environment: %q %v", s.metricsListen, err)
	}
	s, err = parseOAuthBroker(f.args("-metrics-listen", "127.0.0.1:9191"), env, io.Discard)
	if err != nil || s.metricsListen != "127.0.0.1:9191" {
		t.Fatalf("a flag wins: %q %v", s.metricsListen, err)
	}
	for name, value := range map[string]string{"the main address": "127.0.0.1:0", "not an address": brokerSentinel("metrics")} {
		_, err := parseOAuthBroker(f.args("-metrics-listen", value), brokerEnv(nil), io.Discard)
		if err == nil {
			t.Errorf("%s was accepted", name)
		} else if strings.Contains(err.Error(), value) {
			t.Errorf("%s: the message repeats the value: %v", name, err)
		}
	}
}

func TestBrokerWontStartWhenItsMetricsAddressIsTakenAndReleasesTheMainOne(t *testing.T) {
	taken, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer taken.Close()
	main := freeBrokerAddress(t)
	f := newBrokerFiles(t)
	args := append(f.args("-metrics-listen", taken.Addr().String()), "-listen", main)
	err = runOAuthBroker(context.Background(), args, brokerEnv(nil), io.Discard, nil)
	if err == nil || strings.Contains(err.Error(), taken.Addr().String()) {
		t.Fatalf("error: %v", err)
	}
	ln, err := net.Listen("tcp", main)
	if err != nil {
		t.Fatalf("the main listener was left open: %v", err)
	}
	ln.Close()
}
