package agentrt

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"
)

type idleClosingRuntime struct {
	mu       sync.Mutex
	received []string
}

func (r *idleClosingRuntime) requests() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.received)
}

func (r *idleClosingRuntime) serve(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	reader := bufio.NewReader(conn)
	req, err := http.ReadRequest(reader)
	if err != nil {
		return
	}
	if _, err := io.Copy(io.Discard, req.Body); err != nil {
		return
	}
	r.mu.Lock()
	r.received = append(r.received, req.Method+" "+req.URL.Path)
	r.mu.Unlock()
	if _, err := io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: 27\r\n\r\n{\"id\":7,\"submissionId\":  9}"); err != nil {
		return
	}
	_, _ = conn.Read(make([]byte, 1))
}

func startIdleClosingRuntime(t *testing.T) (*idleClosingRuntime, *Client) {
	t.Helper()
	dir, err := os.MkdirTemp("", "taskto-agent-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	socket := filepath.Join(dir, "agent.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	r := &idleClosingRuntime{}
	var serving sync.WaitGroup
	serving.Go(func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			serving.Go(func() { r.serve(conn) })
		}
	})
	t.Cleanup(func() {
		ln.Close()
		serving.Wait()
	})
	return r, New(socket)
}

func TestARequestNeverMeetsAnIdleConnectionTheRuntimeCloses(t *testing.T) {
	runtime, client := startIdleClosingRuntime(t)
	want := []string{}
	for range 3 {
		if _, err := client.CreateConversation(t.Context()); err != nil {
			t.Fatalf("create: %v", err)
		}
		if _, err := client.Submit(t.Context(), 7, Input{Content: "hello"}); err != nil {
			t.Fatalf("submit: %v", err)
		}
		if err := client.Healthy(t.Context()); err != nil {
			t.Fatalf("health: %v", err)
		}
		want = append(want, "POST /conversations", "POST /conversations/7/submit", "GET /healthz")
	}
	if got := runtime.requests(); !slices.Equal(got, want) {
		t.Fatalf("the runtime received %v, want each request once: %v", got, want)
	}
}
