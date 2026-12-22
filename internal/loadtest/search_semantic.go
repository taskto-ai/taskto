package loadtest

import (
	"context"
	"encoding/json"
	"hash/fnv"
	"math/rand/v2"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

const fakeEmbeddingDims = 32

type fakeEmbeddings struct {
	URL       string
	srv       *http.Server
	requests  atomic.Int64
	inputs    atomic.Int64
	sentinels atomic.Int64
}

func startFakeEmbeddings() (*fakeEmbeddings, error) {
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	f := &fakeEmbeddings{URL: "http://" + ln.Addr().String()}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /embeddings", f.handle)
	f.srv = &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = f.srv.Serve(ln) }()
	return f, nil
}

func (f *fakeEmbeddings) Close() { _ = f.srv.Close() }

func fakeVector(text string) []float64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(text))
	r := rand.New(rand.NewPCG(h.Sum64(), 1))
	v := make([]float64, fakeEmbeddingDims)
	for i := range v {
		v[i] = r.Float64()*2 - 1
	}
	v[0] += 2
	return v
}

type embedItem struct {
	Index     int       `json:"index"`
	Embedding []float64 `json:"embedding"`
}

func (f *fakeEmbeddings) handle(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Input []string `json:"input"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<20)).Decode(&in); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	f.requests.Add(1)
	f.inputs.Add(int64(len(in.Input)))
	data := make([]embedItem, len(in.Input))
	held := false
	for i, text := range in.Input {
		if strings.Contains(text, searchSentinel) {
			f.sentinels.Add(1)
		}
		held = held || strings.Contains(text, searchHold)
		data[i] = embedItem{Index: i, Embedding: fakeVector(text)}
	}
	if held {
		http.Error(w, "held", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"data": data, "usage": map[string]int{"prompt_tokens": len(in.Input)}})
}

func vectorCacheCap(flags []string) int64 {
	for _, flag := range flags {
		name, value, _ := strings.Cut(strings.TrimLeft(flag, "-"), "=")
		if name == "search-vector-cache" {
			return parseCacheSize(value)
		}
	}
	return 0
}

func parseCacheSize(value string) int64 {
	if value == "off" {
		return -1
	}
	units := []struct {
		suffix string
		scale  int64
	}{{"KiB", 1 << 10}, {"MiB", 1 << 20}, {"GiB", 1 << 30}}
	scale := int64(1)
	for _, u := range units {
		if strings.HasSuffix(value, u.suffix) {
			value, scale = strings.TrimSuffix(value, u.suffix), u.scale
		}
	}
	n, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n * scale
}

func (s *searchRun) semanticFailed(sem *SearchSemantic, code string) {
	sem.Status, sem.Code = "failed", CleanCode(code)
	s.fail("semantic_setup_failed")
}

func (s *searchRun) semantic(ctx context.Context) {
	sem := &SearchSemantic{CacheCapBytes: vectorCacheCap(s.env.ServerFlags)}
	s.result.Semantic = sem
	if !s.env.LocalServer || s.env.RSS == nil {
		sem.Status = "skipped_external_server"
		return
	}
	fake, err := startFakeEmbeddings()
	if err != nil {
		s.semanticFailed(sem, "fake_endpoint")
		return
	}
	s.fake = fake
	sem.RSSBeforeKiB = s.env.RSS()
	var account created
	body := map[string]any{"name": "load-embeddings", "base_url": fake.URL, "models": []map[string]string{{"id": searchModel}}}
	if reply := s.w.Admin.Do(ctx, "POST", s.w.path("/providers"), body, &account); !reply.OK() {
		s.semanticFailed(sem, reply.Code)
		return
	}
	s.account = account.ID
	settings := map[string]any{"embeddings": map[string]any{"account": account.ID, "model": searchModel}}
	if reply := s.w.Admin.Do(ctx, "PUT", s.w.path("/search/settings"), settings, nil); !reply.OK() {
		s.semanticFailed(sem, reply.Code)
		return
	}
	for _, space := range s.spaces[:len(s.spaces)-1] {
		if !s.consent(ctx, sem, space) {
			return
		}
	}
	if s.awaitEmbedded(ctx, sem) {
		sem.Status = "measured"
		s.hybrid.Store(true)
	}
}

func (s *searchRun) awaitEmbedded(ctx context.Context, sem *SearchSemantic) bool {
	start := time.Now()
	if st, err := s.state(ctx); err == nil {
		sem.PendingStart = &st.Pending
	}
	s.lastState = nil
	err := s.awaitIndexed(ctx, true)
	if ctx.Err() != nil {
		return false
	}
	sem.EmbedMS = time.Since(start).Milliseconds()
	if s.lastState != nil {
		end := s.lastState.Pending
		sem.PendingEnd = &end
		if sem.PendingStart != nil {
			embedded := max(*sem.PendingStart-end, 0)
			sem.Embedded = &embedded
		}
	}
	if err != nil {
		sem.Status = "timed_out"
		return false
	}
	return true
}

func (s *searchRun) consent(ctx context.Context, sem *SearchSemantic, space int64) bool {
	path := s.w.path("/spaces/", space, "/search/embedding")
	var current struct {
		Endpoint json.RawMessage `json:"endpoint"`
	}
	if reply := s.w.Admin.Do(ctx, "GET", path, nil, &current); !reply.OK() {
		s.semanticFailed(sem, reply.Code)
		return false
	}
	var endpoint struct {
		BaseURL string `json:"base_url"`
	}
	if json.Unmarshal(current.Endpoint, &endpoint) != nil || endpoint.BaseURL != s.fake.URL {
		sem.Status = "failed"
		s.fail("consent_endpoint_mismatch")
		return false
	}
	if reply := s.w.Admin.Do(ctx, "PUT", path, map[string]any{"enabled": true, "endpoint": current.Endpoint}, nil); !reply.OK() {
		s.semanticFailed(sem, reply.Code)
		return false
	}
	sem.Consented++
	s.consented = append(s.consented, space)
	return true
}

func (s *searchRun) stopSemantic(ctx context.Context) {
	if s.account == 0 || ctx.Err() != nil {
		return
	}
	ok := true
	for _, space := range s.consented {
		path := s.w.path("/spaces/", space, "/search/embedding")
		ok = s.w.Admin.Do(ctx, "PUT", path, map[string]any{"enabled": false}, nil).OK() && ok
	}
	ok = s.w.Admin.Do(ctx, "PUT", s.w.path("/search/settings"), map[string]any{"embeddings": nil}, nil).OK() && ok
	ok = s.w.Admin.Do(ctx, "DELETE", s.w.path("/providers/", s.account), nil, nil).OK() && ok
	if !ok {
		s.fail("semantic_teardown_failed")
	}
}

func (s *searchRun) closeSemantic() {
	s.closeOnce.Do(s.closeFake)
}

func (s *searchRun) closeFake() {
	sem, fake := s.result.Semantic, s.fake
	if sem == nil || fake == nil {
		return
	}
	if sem.Status == "measured" {
		sem.RSSAfterKiB = s.env.RSS()
	}
	sem.RSSMeasured = sem.RSSBeforeKiB > 0 && sem.RSSAfterKiB > 0
	if !sem.RSSMeasured {
		sem.RSSBeforeKiB, sem.RSSAfterKiB = 0, 0
	}
	sem.Requests, sem.Inputs = fake.requests.Load(), fake.inputs.Load()
	if fake.sentinels.Load() > 0 {
		s.fail("embedded_without_consent")
	}
	fake.Close()
}
