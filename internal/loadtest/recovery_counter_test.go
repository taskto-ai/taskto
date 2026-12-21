package loadtest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

type counterServer struct {
	docStatus, cardStatus int
	docCode, cardCode     string
	drop                  atomic.Bool
}

func (s *counterServer) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	if s.drop.Load() {
		conn, _, err := rw.(http.Hijacker).Hijack()
		if err == nil {
			_ = conn.Close()
		}
		return
	}
	status, code, body := s.docStatus, s.docCode, `{"doc":{"version":"v1"}}`
	if strings.Contains(r.URL.Path, "/cards/") {
		status, code, body = s.cardStatus, s.cardCode, `{"version":2}`
	}
	if status >= 400 {
		rw.WriteHeader(status)
		_, _ = rw.Write([]byte(`{"error":"x","code":"` + code + `"}`))
		return
	}
	_, _ = rw.Write([]byte(body))
}

func counterWorld(t *testing.T, s *counterServer) (*World, *counterRun) {
	t.Helper()
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	client, err := NewClient(srv.URL, false)
	if err != nil {
		t.Fatal(err)
	}
	return &World{Admin: client, Workspace: 1}, &counterRun{space: 2, board: 3, card: 4, version: 1}
}

func TestTheCounterWriterNamesTheRefusalInItsExit(t *testing.T) {
	for name, tc := range map[string]struct {
		server *counterServer
		want   string
	}{
		"stale base version":  {&counterServer{docStatus: 409, docCode: "doc_changed"}, "document_write_failed_doc_changed"},
		"document is created": {&counterServer{docStatus: 409, docCode: "doc_exists"}, "document_write_failed_doc_exists"},
		"unlisted code":       {&counterServer{docStatus: 400, docCode: "not_in_the_list"}, "document_write_failed_other"},
		"no code":             {&counterServer{docStatus: 503}, "document_write_failed_http_503"},
		"stale card version":  {&counterServer{cardStatus: 409, cardCode: "card_changed"}, "card_write_failed_card_changed"},
		"card refused":        {&counterServer{cardStatus: 403, cardCode: "forbidden"}, "card_write_failed_other"},
	} {
		t.Run(name, func(t *testing.T) {
			w, c := counterWorld(t, tc.server)
			if got := w.writeCounter(context.Background(), c); got != tc.want {
				t.Fatalf("exit %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAWriteLostToTheKillEndsTheWriterAsKilledAndAnyOtherLossFailsIt(t *testing.T) {
	s := &counterServer{}
	s.drop.Store(true)
	w, c := counterWorld(t, s)
	if got := w.writeCounter(context.Background(), c); got != "document_write_failed_network" {
		t.Fatalf("a dropped connection before the kill: %q", got)
	}
	c.killed.Store(true)
	if got := w.writeCounter(context.Background(), c); got != writerKilled {
		t.Fatalf("a dropped connection after the kill: %q", got)
	}
}

func TestARefusedWriteAfterTheKillStillFailsTheWriter(t *testing.T) {
	w, c := counterWorld(t, &counterServer{docStatus: 409, docCode: "doc_changed"})
	c.killed.Store(true)
	if got := w.writeCounter(context.Background(), c); got != "document_write_failed_doc_changed" {
		t.Fatalf("exit %q", got)
	}
}

func TestACancelledWriterIsCancelledWhateverTheReply(t *testing.T) {
	s := &counterServer{}
	s.drop.Store(true)
	w, c := counterWorld(t, s)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := w.writeCounter(ctx, c); got != writerCancelled {
		t.Fatalf("exit %q", got)
	}
}
