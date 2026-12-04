package nodes

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func tcpPair(t *testing.T) (net.Conn, net.Conn) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	accepted := make(chan net.Conn, 1)
	go func() {
		c, err := listener.Accept()
		if err != nil {
			close(accepted)
			return
		}
		accepted <- c
	}()
	a, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	b := <-accepted
	if b == nil {
		t.Fatal("no connection accepted")
	}
	t.Cleanup(func() { _ = a.Close(); _ = b.Close() })
	return a, b
}

type nodeLink struct {
	client *http.ClientConn
	conn   net.Conn
	ended  chan error
}

func startNodeLink(t *testing.T) nodeLink {
	t.Helper()
	gate, node := tcpPair(t)
	ended := make(chan error, 1)
	go func() { ended <- serveNodeLink(node, nodeWorkerAPI(nil)) }()
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	transport := &http.Transport{Protocols: protocols, DialContext: func(context.Context, string, string) (net.Conn, error) { return gate, nil }}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	client, err := transport.NewClientConn(ctx, "http", "node:80")
	if err != nil {
		t.Fatal(err)
	}
	return nodeLink{client: client, conn: gate, ended: ended}
}

func (l nodeLink) do(t *testing.T, method, path string, body io.Reader) (int, []byte) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, "http://node"+path, body)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := l.client.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, data
}

func TestTheNodeServesOnlyAFixedHealthAnswer(t *testing.T) {
	link := startNodeLink(t)
	status, body := link.do(t, http.MethodGet, "/health", nil)
	if status != http.StatusOK {
		t.Fatalf("status %d", status)
	}
	var fields map[string]any
	if err := json.Unmarshal(body, &fields); err != nil {
		t.Fatal(err)
	}
	if len(fields) != 7 || fields["protocol"] != float64(pairProtocol) || fields["version"] == "" || fields["os"] == "" || fields["arch"] == "" {
		t.Fatalf("health: %s", body)
	}
	for _, tc := range []struct {
		method, path string
		body         string
		want         int
	}{
		{http.MethodHead, "/health", "", http.StatusMethodNotAllowed},
		{http.MethodPost, "/health", "x", http.StatusMethodNotAllowed},
		{http.MethodPut, "/health", strings.Repeat("x", 1<<20), http.StatusMethodNotAllowed},
		{http.MethodDelete, "/health", "", http.StatusMethodNotAllowed},
		{http.MethodGet, "/", "", http.StatusNotFound},
		{http.MethodGet, "/health/", "", http.StatusNotFound},
		{http.MethodGet, "/turns", "", http.StatusNotFound},
		{http.MethodPost, "/anything", "x", http.StatusNotFound},
	} {
		var reader io.Reader
		if tc.body != "" {
			reader = strings.NewReader(tc.body)
		}
		if status, _ := link.do(t, tc.method, tc.path, reader); status != tc.want {
			t.Errorf("%s %s: status %d, want %d", tc.method, tc.path, status, tc.want)
		}
	}
}

func TestTheNodeRefusesHTTP1OnTheLink(t *testing.T) {
	gate, node := tcpPair(t)
	ended := make(chan error, 1)
	go func() { ended <- serveNodeLink(node, nodeWorkerAPI(nil)) }()
	if _, err := io.WriteString(gate, "GET /health HTTP/1.1\r\nHost: node\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	_ = gate.SetReadDeadline(time.Now().Add(3 * time.Second))
	data, _ := io.ReadAll(gate)
	if strings.Contains(string(data), "200") || strings.Contains(string(data), "version") {
		t.Fatalf("an HTTP/1 request was served: %q", data)
	}
	select {
	case err := <-ended:
		_ = err
	case <-time.After(3 * time.Second):
		t.Fatal("the node kept serving a link that does not speak HTTP/2")
	}
}

func TestTheNodeEndsWhenTheLinkEndsAndNotBefore(t *testing.T) {
	link := startNodeLink(t)
	time.Sleep(600 * time.Millisecond)
	select {
	case err := <-link.ended:
		t.Fatalf("the node left an idle link: %v", err)
	default:
	}
	if status, _ := link.do(t, http.MethodGet, "/health", nil); status != http.StatusOK {
		t.Fatalf("status %d after an idle wait", status)
	}
	_ = link.conn.Close()
	select {
	case err := <-link.ended:
		if !errors.Is(err, errNodeLinkClosed) {
			t.Fatalf("got %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the node did not stop when its socket ended")
	}
}

func TestTheNodeLinkHasNoTimerThatEndsAnIdleWaitAndBoundedRequests(t *testing.T) {
	server := newNodeLinkServer(nodeWorkerAPI(nil), func() {})
	if server.ReadTimeout != 0 || server.ReadHeaderTimeout != 0 || server.WriteTimeout != 0 || server.IdleTimeout != 0 {
		t.Fatalf("a timer would end an idle link: %v %v %v %v", server.ReadTimeout, server.ReadHeaderTimeout, server.WriteTimeout, server.IdleTimeout)
	}
	if server.MaxHeaderBytes != nodeMaxHeaderBytes || server.HTTP2 == nil || server.HTTP2.MaxConcurrentStreams != nodeMaxStreams {
		t.Fatal("the link's request bounds are not set")
	}
	if server.Protocols.HTTP1() || !server.Protocols.UnencryptedHTTP2() || server.Protocols.HTTP2() {
		t.Fatal("the link must speak unencrypted HTTP/2 only")
	}
}
