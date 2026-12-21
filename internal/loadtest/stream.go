package loadtest

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type StreamEvent struct {
	Type string
	At   time.Time
	Data string
}

type Stream struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func (c *Client) Watch(ctx context.Context, path string, on func(StreamEvent)) (*Stream, Reply) {
	ctx, cancel := context.WithCancel(ctx)
	req, err := c.request(ctx, http.MethodGet, path, nil)
	if err != nil {
		cancel()
		return nil, Reply{Code: "request"}
	}
	start := time.Now()
	resp, err := (&http.Client{Transport: c.http.Transport, Jar: c.http.Jar}).Do(req)
	if err != nil {
		cancel()
		return nil, Reply{Code: networkCode(err), Elapsed: time.Since(start)}
	}
	reply := Reply{Status: resp.StatusCode, Elapsed: time.Since(start)}
	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
		_ = resp.Body.Close()
		cancel()
		var apiErr struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(raw, &apiErr)
		reply.Code = CleanCode(apiErr.Code)
		if apiErr.Code == "" {
			reply.Code = fmt.Sprintf("http_%d", resp.StatusCode)
		}
		return nil, reply
	}
	s := &Stream{cancel: cancel, done: make(chan struct{})}
	go s.pump(resp, on)
	return s, reply
}

func (s *Stream) pump(resp *http.Response, on func(StreamEvent)) {
	defer close(s.done)
	defer resp.Body.Close()
	reader := bufio.NewReaderSize(resp.Body, 1<<20)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		data, ok := strings.CutPrefix(strings.TrimSuffix(line, "\n"), "data: ")
		if !ok {
			continue
		}
		var event struct {
			Type string `json:"type"`
		}
		if json.Unmarshal([]byte(data), &event) == nil {
			on(StreamEvent{Type: event.Type, At: time.Now(), Data: data})
		}
	}
}

func (s *Stream) Ended() <-chan struct{} { return s.done }

func (s *Stream) Close() {
	s.cancel()
	<-s.done
}
