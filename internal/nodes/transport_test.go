package nodes

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/websocket"
)

func tunnelPair(t *testing.T) (*tunnelConn, *websocket.Conn) {
	t.Helper()
	accepted := make(chan *websocket.Conn, 1)
	release := make(chan struct{})
	server := httptest.NewServer(websocket.Handler(func(ws *websocket.Conn) { accepted <- ws; <-release }))
	t.Cleanup(func() { close(release); server.Close() })
	ws, err := websocket.Dial("ws"+strings.TrimPrefix(server.URL, "http"), "", server.URL)
	if err != nil {
		t.Fatal(err)
	}
	peer := <-accepted
	t.Cleanup(func() { _ = ws.Close(); _ = peer.Close() })
	return newTunnelConn(ws), peer
}

type tunnelTestListener struct {
	conn     net.Conn
	accepted bool
	done     <-chan struct{}
	cancel   context.CancelFunc
}

func (l *tunnelTestListener) Accept() (net.Conn, error) {
	if l.accepted {
		<-l.done
		return nil, net.ErrClosed
	}
	l.accepted = true
	return l.conn, nil
}

func (l *tunnelTestListener) Addr() net.Addr { return l.conn.LocalAddr() }
func (l *tunnelTestListener) Close() error   { l.cancel(); return nil }

func TestTunnelHTTP2Health(t *testing.T) {
	conn, peer := tunnelPair(t)
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	ctx, cancel := context.WithCancel(context.Background())
	listener := &tunnelTestListener{conn: newTunnelConn(peer), done: ctx.Done(), cancel: cancel}
	done, serving := make(chan struct{}), make(chan error, 1)
	node := &http.Server{
		Protocols:         protocols,
		ReadHeaderTimeout: 2 * time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || r.URL.Path != "/health" {
				http.NotFound(w, r)
				return
			}
			_, _ = io.WriteString(w, "healthy")
		}),
		ConnState: func(_ net.Conn, state http.ConnState) {
			if state == http.StateClosed {
				close(done)
			}
		},
	}
	go func() { serving <- node.Serve(listener) }()
	t.Cleanup(func() {
		if err := node.Close(); err != nil {
			t.Errorf("close test server: %v", err)
		}
		if err := <-serving; !errors.Is(err, http.ErrServerClosed) {
			t.Errorf("test server stopped: %v", err)
		}
	})
	registry := NewRegistry()
	entry, _, err := registry.Reserve(1, 1, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !entry.Join(conn) {
		t.Fatal("join failed")
	}
	transport := &http.Transport{
		Protocols: protocols,
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			return conn, nil
		},
	}
	requestCtx, stop := context.WithTimeout(t.Context(), 2*time.Second)
	defer stop()
	cc, err := transport.NewClientConn(requestCtx, "http", "node:80")
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(requestCtx, http.MethodGet, "http://node/health", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := cc.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	_ = resp.Body.Close()
	if err != nil || resp.StatusCode != http.StatusOK || resp.ProtoMajor != 2 || string(body) != "healthy" {
		t.Fatalf("health: %s %q %v", resp.Status, body, err)
	}
	if err := entry.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("node did not stop")
	}
	if err := registry.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestTunnelFrameBoundsAndTypes(t *testing.T) {
	t.Run("outgoing chunks", func(t *testing.T) {
		c, peer := tunnelPair(t)
		payload := bytes.Repeat([]byte("x"), tunnelFrameLimit*2+1)
		done := make(chan error, 1)
		go func() { _, err := c.Write(payload); done <- err }()
		var got []byte
		for range 3 {
			var frame []byte
			if err := tunnelCodec.Receive(peer, &frame); err != nil {
				t.Fatal(err)
			}
			if len(frame) > tunnelFrameLimit {
				t.Fatal("oversized outgoing frame")
			}
			got = append(got, frame...)
		}
		if err := <-done; err != nil || !bytes.Equal(got, payload) {
			t.Fatalf("write: %v", err)
		}
	})
	for _, tc := range []struct {
		name  string
		value any
		want  error
	}{{"text", "text", errTunnelFrameType}, {"oversized", bytes.Repeat([]byte("x"), tunnelFrameLimit+1), websocket.ErrFrameTooLarge}} {
		t.Run(tc.name, func(t *testing.T) {
			c, peer := tunnelPair(t)
			go func() { _ = websocket.Message.Send(peer, tc.value) }()
			_, err := c.Read(make([]byte, 1))
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v", err)
			}
			_, err = c.Read(make([]byte, 1))
			if !errors.Is(err, tc.want) {
				t.Fatalf("error not terminal: %v", err)
			}
		})
	}
}

func TestTunnelDeadlineAndCloseUnblockRead(t *testing.T) {
	c, _ := tunnelPair(t)
	if err := c.SetReadDeadline(time.Now().Add(20 * time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	_, err := c.Read(make([]byte, 1))
	var ne net.Error
	if !errors.As(err, &ne) || !ne.Timeout() {
		t.Fatalf("deadline: %v", err)
	}
	c2, _ := tunnelPair(t)
	done := make(chan error, 1)
	go func() { _, err := c2.Read(make([]byte, 1)); done <- err }()
	if err := c2.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("read succeeded")
		}
	case <-time.After(time.Second):
		t.Fatal("close did not unblock read")
	}
	if err := c2.Close(); err != nil {
		t.Fatal(err)
	}
}
