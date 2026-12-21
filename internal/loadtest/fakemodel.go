package loadtest

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"sync"
	"time"
)

const (
	fakeModelID  = "load-fake"
	fakeModelKey = "fake-key-for-load-tests"
)

var turnMarker = regexp.MustCompile(`load-turn-[a-z0-9]+(?:-[a-z0-9]+)*`)

type FakeModel struct {
	URL       string
	events    int
	delay     time.Duration
	server    *http.Server
	mu        sync.Mutex
	started   map[string]int
	completed map[string]int
}

func StartFakeModel(events int, delay time.Duration) (*FakeModel, error) {
	listener, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	m := &FakeModel{
		URL: "http://" + listener.Addr().String() + "/v1", events: events, delay: delay,
		started: map[string]int{}, completed: map[string]int{},
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/chat/completions", m.handle)
	m.server = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = m.server.Serve(listener) }()
	return m, nil
}

func (m *FakeModel) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if m.server.Shutdown(ctx) != nil {
		_ = m.server.Close()
	}
}

func (m *FakeModel) Turns() (started, completed map[string]int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	started, completed = map[string]int{}, map[string]int{}
	for k, v := range m.started {
		started[k] = v
	}
	for k, v := range m.completed {
		completed[k] = v
	}
	return started, completed
}

func (m *FakeModel) count(counts map[string]int, marker string) {
	m.mu.Lock()
	counts[marker]++
	m.mu.Unlock()
}

func lastUserMarker(raw []byte) string {
	var body struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	if json.Unmarshal(raw, &body) != nil {
		return ""
	}
	for i := len(body.Messages) - 1; i >= 0; i-- {
		if body.Messages[i].Role == "user" {
			return turnMarker.FindString(string(body.Messages[i].Content))
		}
	}
	return ""
}

func (m *FakeModel) handle(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	if err != nil {
		http.Error(w, "", http.StatusBadRequest)
		return
	}
	marker := lastUserMarker(raw)
	if marker != "" {
		m.count(m.started, marker)
	}
	w.Header().Set("Content-Type", "text/event-stream")
	out := bufio.NewWriter(w)
	flusher, _ := w.(http.Flusher)
	chunk := func(delta map[string]any, finish any) {
		payload, _ := json.Marshal(map[string]any{
			"id": "chatcmpl-load", "object": "chat.completion.chunk", "created": 0, "model": fakeModelID,
			"choices": []any{map[string]any{"index": 0, "delta": delta, "finish_reason": finish}},
		})
		_, _ = fmt.Fprintf(out, "data: %s\n\n", payload)
		_ = out.Flush()
		if flusher != nil {
			flusher.Flush()
		}
	}
	chunk(map[string]any{"role": "assistant", "content": ""}, nil)
	for range m.events {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(m.delay):
		}
		chunk(map[string]any{"content": "word "}, nil)
	}
	chunk(map[string]any{}, "stop")
	_, _ = io.WriteString(out, "data: [DONE]\n\n")
	_ = out.Flush()
	if marker != "" && r.Context().Err() == nil {
		m.count(m.completed, marker)
	}
}
