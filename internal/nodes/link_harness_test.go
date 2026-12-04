package nodes

import (
	"context"
	"io"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"
)

type gateHarness struct {
	t       *testing.T
	conn    net.Conn
	reader  linkReader
	writer  *linkWriter
	frames  chan linkFrame
	readErr chan error

	mu      sync.Mutex
	inbound map[uint32]chan []byte
}

func newGateHarness(t *testing.T, conn net.Conn) *gateHarness {
	t.Helper()
	h := &gateHarness{
		t: t, conn: conn,
		reader:  linkReader{conn: conn, within: 5 * time.Second},
		writer:  &linkWriter{conn: conn, limit: 5 * time.Second},
		frames:  make(chan linkFrame, 256),
		readErr: make(chan error, 1),
		inbound: map[uint32]chan []byte{},
	}
	go h.loop()
	return h
}

func (h *gateHarness) loop() {
	for {
		f, err := h.reader.next()
		if err != nil {
			h.readErr <- err
			close(h.frames)
			return
		}
		h.mu.Lock()
		in := h.inbound[f.id]
		h.mu.Unlock()
		switch {
		case in != nil && f.kind == frameData:
			in <- f.payload
		case in != nil && f.kind == frameClose:
			close(in)
			h.mu.Lock()
			delete(h.inbound, f.id)
			h.mu.Unlock()
		default:
			h.frames <- f
		}
	}
}

func (h *gateHarness) send(kind byte, id uint32, payload []byte) {
	h.t.Helper()
	if err := h.writer.write(kind, id, payload); err != nil {
		h.t.Fatalf("send frame %d: %v", kind, err)
	}
}

func (h *gateHarness) trySend(kind byte, id uint32, payload []byte) {
	_ = h.writer.write(kind, id, payload)
}

func (h *gateHarness) next(within time.Duration) (linkFrame, bool) {
	h.t.Helper()
	select {
	case f, ok := <-h.frames:
		return f, ok
	case <-time.After(within):
		h.t.Fatal("no frame from the node")
		return linkFrame{}, false
	}
}

func (h *gateHarness) tunnel(id uint32) net.Conn {
	h.t.Helper()
	client, server := net.Pipe()
	in := make(chan []byte, 256)
	h.mu.Lock()
	h.inbound[id] = in
	h.mu.Unlock()
	go func() {
		for p := range in {
			if _, err := server.Write(p); err != nil {
				break
			}
		}
		_ = server.Close()
	}()
	go func() {
		buf := make([]byte, 4096)
		for {
			n, err := server.Read(buf)
			if n > 0 {
				if h.writer.write(frameData, id, buf[:n]) != nil {
					return
				}
			}
			if err != nil {
				h.trySend(frameClose, id, nil)
				return
			}
		}
	}()
	h.send(frameOpen, id, nil)
	h.t.Cleanup(func() { _ = client.Close() })
	return client
}

func h2Client(t *testing.T, conn net.Conn) *http.ClientConn {
	t.Helper()
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	tr := &http.Transport{Protocols: protocols, DialContext: func(context.Context, string, string) (net.Conn, error) { return conn, nil }}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cc, err := tr.NewClientConn(ctx, "http", "node:80")
	if err != nil {
		t.Fatal(err)
	}
	return cc
}

func get(t *testing.T, cc *http.ClientConn, path string) (int, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://node"+path, nil)
	req.Header.Set(IdentityHeader, testAccount.Identity)
	resp, err := cc.RoundTrip(req)
	if err != nil {
		return 0, err.Error()
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}
