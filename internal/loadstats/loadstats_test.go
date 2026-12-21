package loadstats

import (
	"bufio"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type tick struct {
	mu sync.Mutex
	at time.Time
}

func (c *tick) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.at
}

func (c *tick) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.at = c.at.Add(d)
}

func serve(s *Stats, mux *http.ServeMux, method, target string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	s.Handler(mux).ServeHTTP(rec, httptest.NewRequest(method, target, nil))
	return rec
}

func find(t *testing.T, r Report, pattern string) Route {
	t.Helper()
	for _, route := range r.Routes {
		if route.Route == pattern {
			return route
		}
	}
	t.Fatalf("no route %q in %+v", pattern, r.Routes)
	return Route{}
}

func TestRequestsAreCountedByRoutePatternAndStatusClass(t *testing.T) {
	clock := &tick{at: time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)}
	s := New(clock.now)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/workspaces/{workspace}/things/{thing}", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("thing") == "bad" {
			http.Error(w, "no", http.StatusBadRequest)
			return
		}
		clock.advance(30 * time.Millisecond)
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("POST /api/boom", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	serve(s, mux, http.MethodGet, "/api/workspaces/1/things/a")
	serve(s, mux, http.MethodGet, "/api/workspaces/2/things/b?x=1")
	serve(s, mux, http.MethodGet, "/api/workspaces/3/things/bad")
	serve(s, mux, http.MethodPost, "/api/boom")
	r := s.Report()
	things := find(t, r, "GET /api/workspaces/{workspace}/things/{thing}")
	if things.Requests != 3 || things.Classes.Success != 2 || things.Classes.ClientError != 1 {
		t.Fatalf("%+v", things)
	}
	if got := find(t, r, "POST /api/boom").Classes.ServerError; got != 1 {
		t.Fatalf("server errors = %d", got)
	}
	if r.Requests != 4 || r.Classes.Success != 2 || r.Classes.ClientError != 1 || r.Classes.ServerError != 1 {
		t.Fatalf("%+v", r)
	}
	var inBucket int64
	for _, b := range things.LatencyMillis {
		if b.UpToMillis != nil && *b.UpToMillis == 50 {
			inBucket = b.Count
		}
	}
	if inBucket != 2 {
		t.Fatalf("30 ms requests in the 50 ms bucket: %d of %+v", inBucket, things.LatencyMillis)
	}
	if last := things.LatencyMillis[len(things.LatencyMillis)-1]; last.UpToMillis != nil {
		t.Fatalf("the last bucket has a bound: %+v", last)
	}
	var total int64
	for _, b := range things.LatencyMillis {
		total += b.Count
	}
	if total != things.Requests {
		t.Fatalf("buckets hold %d of %d requests", total, things.Requests)
	}
	if things.TotalMillis != 60 {
		t.Fatalf("total %d ms", things.TotalMillis)
	}
}

func TestNothingOfTheRequestButItsPatternReachesTheReport(t *testing.T) {
	s := New(nil)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/workspaces/{workspace}/spaces/{space}/docs/{path...}", func(http.ResponseWriter, *http.Request) {})
	serve(s, mux, http.MethodGet, "/api/workspaces/7731/spaces/9142/docs/private/plan.md?token=sekret-tok&user=u-5521")
	serve(s, mux, http.MethodGet, "/nowhere/sekret-path/5521?token=sekret-tok")
	r := s.Report()
	if len(r.Routes) != 2 {
		t.Fatalf("%+v", r.Routes)
	}
	find(t, r, "GET /api/workspaces/{workspace}/spaces/{space}/docs/{path...}")
	find(t, r, Unmatched)
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"7731", "9142", "private", "plan.md", "sekret", "5521", "u-"} {
		if strings.Contains(string(raw), secret) {
			t.Errorf("%q of the request is in the report: %s", secret, raw)
		}
	}
}

func TestInFlightRequestsAreCountedWhileTheyRun(t *testing.T) {
	s := New(nil)
	started, release := make(chan struct{}), make(chan struct{})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /slow", func(http.ResponseWriter, *http.Request) {
		started <- struct{}{}
		<-release
	})
	done := make(chan struct{})
	go func() {
		serve(s, mux, http.MethodGet, "/slow")
		close(done)
	}()
	<-started
	if got := s.Report().InFlight; got != 1 {
		t.Fatalf("in flight = %d", got)
	}
	close(release)
	<-done
	if got := s.Report().InFlight; got != 0 {
		t.Fatalf("in flight after = %d", got)
	}
}

func TestBusyReturnsAreCounted(t *testing.T) {
	s := New(nil)
	s.Busy()
	s.Busy()
	if got := s.Report().SQLite.BusyReturns; got != 2 {
		t.Fatalf("busy returns = %d", got)
	}
}

func TestStreamingAndUpgradesStillWorkThroughTheRecorder(t *testing.T) {
	s := New(nil)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /stream", func(w http.ResponseWriter, _ *http.Request) {
		f, ok := w.(http.Flusher)
		if !ok {
			t.Error("the writer cannot flush")
			return
		}
		_, _ = w.Write([]byte("a"))
		f.Flush()
	})
	mux.HandleFunc("GET /upgrade", func(w http.ResponseWriter, _ *http.Request) {
		h, ok := w.(http.Hijacker)
		if !ok {
			t.Error("the writer cannot hijack")
			return
		}
		conn, rw, err := h.Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = rw.WriteString("HTTP/1.1 101 Switching Protocols\r\n\r\n")
		_ = rw.Flush()
	})
	srv := httptest.NewServer(s.Handler(mux))
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/stream")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	conn, err := net.Dial("tcp", srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	_, _ = conn.Write([]byte("GET /upgrade HTTP/1.1\r\nHost: x\r\n\r\n"))
	line, _ := bufio.NewReader(conn).ReadString('\n')
	_ = conn.Close()
	if !strings.Contains(line, "101") {
		t.Fatalf("upgrade line %q", line)
	}
	deadline := time.Now().Add(2 * time.Second)
	for s.Report().InFlight != 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	r := s.Report()
	if find(t, r, "GET /stream").Classes.Success != 1 || find(t, r, "GET /upgrade").Classes.Informational != 1 {
		t.Fatalf("%+v", r.Routes)
	}
}

func TestAPanickingHandlerIsCountedAsAServerErrorAndPanicsOn(t *testing.T) {
	s := New(nil)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /boom", func(http.ResponseWriter, *http.Request) { panic("the handler failed") })
	var got any
	func() {
		defer func() { got = recover() }()
		serve(s, mux, http.MethodGet, "/boom")
	}()
	if got != "the handler failed" {
		t.Fatalf("the panic value was %v", got)
	}
	r := s.Report()
	if c := find(t, r, "GET /boom").Classes; c.ServerError != 1 || c.Success != 0 {
		t.Fatalf("%+v", c)
	}
	if r.InFlight != 0 {
		t.Fatalf("in flight = %d", r.InFlight)
	}
}

func TestAPanicAfterAStatusWasWrittenIsStillAServerError(t *testing.T) {
	s := New(nil)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /late", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		panic("late")
	})
	func() {
		defer func() { _ = recover() }()
		serve(s, mux, http.MethodGet, "/late")
	}()
	if c := find(t, s.Report(), "GET /late").Classes; c.ServerError != 1 || c.Success != 0 {
		t.Fatalf("%+v", c)
	}
}

func TestLatencyIsComparedWithTheBoundsInNanoseconds(t *testing.T) {
	clock := &tick{at: time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)}
	s := New(clock.now)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /edge", func(http.ResponseWriter, *http.Request) {
		clock.advance(5*time.Millisecond + 900*time.Microsecond)
	})
	serve(s, mux, http.MethodGet, "/edge")
	counts := map[int64]int64{}
	for _, b := range find(t, s.Report(), "GET /edge").LatencyMillis {
		if b.UpToMillis != nil {
			counts[*b.UpToMillis] = b.Count
		}
	}
	if counts[5] != 0 || counts[10] != 1 {
		t.Fatalf("5.9 ms was counted as %+v", counts)
	}
}

type readerFromWriter struct {
	http.ResponseWriter
	read int64
}

func (w *readerFromWriter) ReadFrom(src io.Reader) (int64, error) {
	n, err := io.Copy(io.Discard, src)
	w.read += n
	return n, err
}

func TestTheRecorderKeepsTheSendfilePathOfTheUnderlyingWriter(t *testing.T) {
	s := New(nil)
	under := &readerFromWriter{ResponseWriter: httptest.NewRecorder()}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /file", func(w http.ResponseWriter, _ *http.Request) {
		rf, ok := w.(io.ReaderFrom)
		if !ok {
			t.Error("the writer cannot read from a source")
			return
		}
		if _, err := rf.ReadFrom(strings.NewReader("0123456789")); err != nil {
			t.Error(err)
		}
	})
	s.Handler(mux).ServeHTTP(under, httptest.NewRequest(http.MethodGet, "/file", nil))
	if under.read != 10 {
		t.Fatalf("the underlying ReadFrom read %d bytes", under.read)
	}
	if find(t, s.Report(), "GET /file").Classes.Success != 1 {
		t.Fatalf("%+v", s.Report().Routes)
	}
}

func TestTheRecorderCopiesWhenTheUnderlyingWriterHasNoReadFrom(t *testing.T) {
	s := New(nil)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /file", func(w http.ResponseWriter, _ *http.Request) {
		if _, err := w.(io.ReaderFrom).ReadFrom(strings.NewReader("abc")); err != nil {
			t.Error(err)
		}
	})
	rec := serve(s, mux, http.MethodGet, "/file")
	if rec.Body.String() != "abc" || find(t, s.Report(), "GET /file").Classes.Success != 1 {
		t.Fatalf("%q %+v", rec.Body.String(), s.Report().Routes)
	}
}

type discard struct{ header http.Header }

func (d *discard) Header() http.Header         { return d.header }
func (d *discard) Write(p []byte) (int, error) { return len(p), nil }
func (d *discard) WriteHeader(int)             {}

func benchHandler(b *testing.B, wrap func(http.Handler) http.Handler) {
	b.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/workspaces/{workspace}/things/{thing}", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("ok"))
	})
	h := wrap(mux)
	req := httptest.NewRequest(http.MethodGet, "/api/workspaces/1/things/2", nil)
	w := &discard{header: http.Header{}}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		h.ServeHTTP(w, req)
	}
}

func BenchmarkHandlerPlain(b *testing.B) {
	benchHandler(b, func(h http.Handler) http.Handler { return h })
}

func BenchmarkHandlerWrapped(b *testing.B) {
	s := New(nil)
	benchHandler(b, s.Handler)
}
