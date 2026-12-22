package loadtest

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSearchConfigRefusesWhatCannotRun(t *testing.T) {
	for name, cfg := range map[string]SearchConfig{
		"rungs that fall":        {Rungs: []int{1000, 500}},
		"rungs that repeat":      {Rungs: []int{1000, 1000}},
		"a first rung too small": {Rungs: []int{50}},
		"too many passages":      {Rungs: []int{1000, 2_000_000}},
		"spaces not divisible":   {Rungs: []int{1000}, Spaces: 25, Readable: 10},
		"too few spaces":         {Rungs: []int{1000}, Spaces: 10, Readable: 10},
		"a negative catch-up":    {Rungs: []int{1000}, CatchUp: -1},
		"negative spaces":        {Rungs: []int{1000}, Spaces: -10},
		"negative readable":      {Rungs: []int{1000}, Readable: -1},
	} {
		if err := (Config{Search: cfg}).Validate(); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if err := (Config{Search: SearchConfig{Rungs: Ladder(true)}}).Validate(); err != nil {
		t.Fatal(err)
	}
	if got := Ladder(false); len(got) != 3 || got[2] != 100_000 {
		t.Fatalf("ladder %v", got)
	}
	if got := Ladder(true); got[3] != 1_000_000 {
		t.Fatalf("large ladder %v", got)
	}
}

func TestSearchDocumentsAreDeterministicAndMarked(t *testing.T) {
	a, b := searchDocument(5, 9, 3, 10), searchDocument(5, 9, 3, 10)
	if a != b || a == searchDocument(6, 9, 3, 10) {
		t.Fatal("documents are not a function of the seed and the sequence")
	}
	if !strings.Contains(a, spaceMarker(3)) || strings.Contains(a, spaceMarker(4)) || strings.Contains(a, searchSentinel) {
		t.Fatalf("markers in %q", a)
	}
	if !strings.Contains(searchDocument(5, 9, 9, 10), searchSentinel) {
		t.Fatal("the last space's documents carry no sentinel")
	}
}

func TestVectorCacheCapReadsTheServerFlag(t *testing.T) {
	for flags, want := range map[string]int64{
		"-search-vector-cache=64MiB": 64 << 20, "--search-vector-cache=2GiB": 2 << 30, "-search-vector-cache=off": -1,
		"-search-vector-cache=4096": 4096, "-search-vector-cache=junk": 0, "-agent": 0,
	} {
		if got := vectorCacheCap([]string{"-agent", flags}); got != want {
			t.Errorf("%s: %d, want %d", flags, got, want)
		}
	}
}

func TestFakeEmbeddingsAnswerOfflineAndSeeASentinel(t *testing.T) {
	f, err := startFakeEmbeddings()
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if !strings.HasPrefix(f.URL, "http://127.0.0.1:") {
		t.Fatalf("the fake endpoint is at %s", f.URL)
	}
	c, _ := NewClient(f.URL, false)
	var reply struct {
		Data []embedItem `json:"data"`
	}
	body := map[string]any{"model": "m", "input": []string{"one", "two " + searchSentinel}}
	if r := c.Do(context.Background(), "POST", "/embeddings", body, &reply); !r.OK() {
		t.Fatalf("status %d", r.Status)
	}
	if len(reply.Data) != 2 || len(reply.Data[1].Embedding) != fakeEmbeddingDims || reply.Data[1].Index != 1 {
		t.Fatalf("reply %+v", reply)
	}
	if f.requests.Load() != 1 || f.inputs.Load() != 2 || f.sentinels.Load() != 1 {
		t.Fatalf("counted %d requests, %d inputs, %d sentinels", f.requests.Load(), f.inputs.Load(), f.sentinels.Load())
	}
}

type stubUser struct {
	allowed      map[int64]bool
	removed      *atomic.Bool
	space0       int64
	leak         bool
	stale        bool
	pageLeak     bool
	postLeak     bool
	laterLeak    bool
	paged        bool
	broken       bool
	flaky        bool
	fulltext     bool
	noPending    bool
	pendingStale bool
}

func (u stubUser) isRemoved() bool { return u.space0 != 0 && u.removed.Load() }

func (u stubUser) hides(id int64) bool { return id == u.space0 && u.removed.Load() && !u.stale }

func (u stubUser) results(q string, offset int, post bool, ids []int64) []map[string]int64 {
	var out []map[string]int64
	if rest, ok := strings.CutPrefix(q, "lsmark"); ok {
		i, _ := strconv.Atoi(strings.TrimSuffix(rest, "x"))
		if id := ids[i]; (u.allowed[id] || u.leak) && !u.hides(id) {
			out = append(out, map[string]int64{"space_id": id})
		}
	} else if u.leak {
		out = append(out, map[string]int64{"space_id": ids[len(ids)-1] + 1})
	} else {
		for _, id := range ids {
			if u.allowed[id] && !u.hides(id) {
				out = append(out, map[string]int64{"space_id": id})
			}
		}
	}
	if u.pageLeak && offset > 0 {
		out = append(out, map[string]int64{"space_id": ids[len(ids)-1] + 1})
	}
	if u.laterLeak && offset > 0 && u.isRemoved() {
		out = append(out, map[string]int64{"space_id": u.space0})
	}
	if post && u.postLeak {
		if u.space0 != 0 {
			if u.isRemoved() {
				out = append(out, map[string]int64{"space_id": u.space0})
			}
		} else {
			out = append(out, map[string]int64{"space_id": ids[len(ids)-1] + 1})
		}
	}
	return out
}

func (u stubUser) serve(w http.ResponseWriter, q string, offset int, post bool, ids []int64) {
	if u.isRemoved() && u.broken {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	if u.flaky && strings.HasPrefix(q, "term") && q != searchFollowUp {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	body := map[string]any{"results": u.results(q, offset, post, ids)}
	if u.paged && !strings.HasPrefix(q, "lsmark") && offset < 40 {
		body["next_offset"] = offset + searchPageLimit
	}
	if post {
		body["mode"] = searchModeHybrid
		if u.fulltext {
			body["mode"] = "fulltext"
		}
		if u.space0 != 0 && !u.noPending && (!u.removed.Load() || u.pendingStale) {
			body["notices"] = []map[string]any{{"code": searchNoticePending, "count": 1}}
		}
	}
	_ = json.NewEncoder(w).Encode(body)
}

func (u stubUser) handler(ids []int64) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/workspaces/1/search", func(w http.ResponseWriter, r *http.Request) {
		offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
		u.serve(w, r.URL.Query().Get("q"), offset, false, ids)
	})
	mux.HandleFunc("POST /api/workspaces/1/search", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Q      string `json:"q"`
			Offset int    `json:"offset"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		u.serve(w, in.Q, in.Offset, true, ids)
	})
	mux.HandleFunc("GET /api/workspaces/1/spaces/{space}/search", func(w http.ResponseWriter, r *http.Request) {
		status := http.StatusForbidden
		if u.leak {
			status = http.StatusOK
		}
		w.WriteHeader(status)
	})
	return mux
}

type stubKit struct {
	probe, removed stubUser
	hybrid         bool
}

func stubbedSearch(t *testing.T, tune func(*stubKit)) *searchRun {
	t.Helper()
	ids := []int64{100, 101, 102, 103}
	removed := &atomic.Bool{}
	admin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			removed.Store(true)
		}
	}))
	t.Cleanup(admin.Close)
	kit := &stubKit{
		probe:   stubUser{removed: removed},
		removed: stubUser{allowed: map[int64]bool{100: true, 101: true}, removed: removed, space0: 100},
	}
	if tune != nil {
		tune(kit)
	}
	client := func(u stubUser) *Actor {
		srv := httptest.NewServer(u.handler(ids))
		t.Cleanup(srv.Close)
		c, err := NewClient(srv.URL, false)
		if err != nil {
			t.Fatal(err)
		}
		return &Actor{Client: c}
	}
	adminClient, _ := NewClient(admin.URL, false)
	sets := []map[int64]bool{{100: true, 101: true}, {102: true, 103: true}}
	s := &searchRun{
		w: &World{Admin: adminClient, Workspace: 1}, cfg: SearchConfig{Spaces: 4, Readable: 2},
		env: SearchEnv{Seed: 1, Duration: 400 * time.Millisecond}, spaces: ids, allowed: sets, result: &SearchResult{},
		pendingPolls: 2,
	}
	for _, set := range sets {
		u := kit.probe
		u.allowed = set
		s.users = append(s.users, client(u))
	}
	s.removed = client(kit.removed)
	if kit.hybrid {
		s.hybrid.Store(true)
		s.result.Semantic = &SearchSemantic{Status: "measured"}
	}
	return s
}

func runStubbedSearch(t *testing.T, tune func(*stubKit)) *SearchResult {
	t.Helper()
	s := stubbedSearch(t, tune)
	s.level(context.Background(), 4, s.removeMidRun)
	s.finish(context.Background())
	return s.result
}

func hybridKit(tune func(*stubKit)) func(*stubKit) {
	return func(k *stubKit) {
		k.hybrid = true
		if tune != nil {
			tune(k)
		}
	}
}

func TestSearchPassesWhenEveryResultIsReadable(t *testing.T) {
	for name, tune := range map[string]func(*stubKit){
		"full text": nil,
		"hybrid":    hybridKit(func(k *stubKit) { k.probe.paged, k.removed.paged = true, true }),
	} {
		res := runStubbedSearch(t, tune)
		if err := res.Err(); err != nil {
			t.Fatalf("%s: %v: %+v %+v", name, err, res.Access, res.Removal)
		}
		a, rem := res.Access, res.Removal
		if a.ResultsChecked == 0 || a.Denied == 0 || a.Controls == 0 || a.Violations != 0 || !rem.Ran || rem.BeforeHits == 0 || rem.FollowUpBefore == 0 {
			t.Fatalf("%s: access %+v removal %+v", name, a, rem)
		}
		if name == "hybrid" && (a.HybridReplies == 0 || rem.PendingBefore == 0 || rem.HybridAfter == 0) {
			t.Fatalf("%s: access %+v removal %+v", name, a, rem)
		}
	}
}

func TestSearchFailsTheRun(t *testing.T) {
	paged := func(k *stubKit) { k.probe.paged, k.removed.paged = true, true }
	for name, tc := range map[string]struct {
		tune func(*stubKit)
		want string
	}{
		"a result of another space": {func(k *stubKit) { k.probe.leak = true }, "leak"},
		"a leak on a later page": {func(k *stubKit) {
			paged(k)
			k.probe.pageLeak = true
		}, "leak"},
		"a leak in the hybrid search": {hybridKit(func(k *stubKit) { k.probe.postLeak = true }), "leak"},
		"a hybrid search that never ran hybrid": {hybridKit(func(k *stubKit) {
			k.probe.fulltext, k.removed.fulltext = true, true
		}), "semantic_inert"},
		"queries that fail":                         {func(k *stubKit) { k.probe.flaky = true }, "search_errors"},
		"a removed member who still gets the space": {func(k *stubKit) { k.removed.stale = true }, "removal_leak"},
		"a removed member's leak on a later page": {func(k *stubKit) {
			paged(k)
			k.removed.laterLeak = true
		}, "removal_leak"},
		"a removed member's hybrid leak":            {hybridKit(func(k *stubKit) { k.removed.postLeak = true }), "removal_leak"},
		"a pending count that outlives the removal": {hybridKit(func(k *stubKit) { k.removed.pendingStale = true }), "removal_leak"},
		"no pending count to remove":                {hybridKit(func(k *stubKit) { k.removed.noPending = true }), "removal_control_failed"},
		"a reply that fails after the removal":      {func(k *stubKit) { k.removed.broken = true }, "removal_check_failed"},
		"a removed member's hybrid search that is not hybrid": {hybridKit(func(k *stubKit) {
			k.removed.fulltext = true
		}), "removal_control_failed"},
	} {
		res := runStubbedSearch(t, tc.tune)
		if res.Failure != tc.want || !errors.Is(res.Err(), ErrSearch) {
			t.Errorf("%s: failure %q, want %q: %+v %+v", name, res.Failure, tc.want, res.Access, res.Removal)
		}
	}
}

func TestSearchIsJudgedOnEnoughQueriesHoweverShortItsLevel(t *testing.T) {
	s := stubbedSearch(t, hybridKit(nil))
	s.env.Duration = time.Millisecond
	s.level(context.Background(), 4, s.removeMidRun)
	s.finish(context.Background())
	if err := s.result.Err(); err != nil {
		t.Fatalf("%v: %+v %+v", err, s.result.Access, s.result.Removal)
	}
	if s.result.Access.Queries < searchJudgedQueries {
		t.Fatalf("judged on %d queries, want at least %d", s.result.Access.Queries, searchJudgedQueries)
	}
}

func TestSearchFailsWhenTheRemovalNeverRan(t *testing.T) {
	s := stubbedSearch(t, nil)
	s.level(context.Background(), 2, func(context.Context) {})
	s.finish(context.Background())
	if s.result.Failure != "removal_not_run" {
		t.Fatalf("failure %q", s.result.Failure)
	}
}

func TestSearchFailsWhenASentinelReachesTheEndpoint(t *testing.T) {
	f, err := startFakeEmbeddings()
	if err != nil {
		t.Fatal(err)
	}
	s := &searchRun{result: &SearchResult{Semantic: &SearchSemantic{Status: "measured"}}, fake: f, env: SearchEnv{RSS: func() int64 { return 0 }}}
	c, _ := NewClient(f.URL, false)
	body := map[string]any{"model": "m", "input": []string{"one " + searchSentinel}}
	if r := c.Do(context.Background(), "POST", "/embeddings", body, nil); !r.OK() {
		t.Fatalf("status %d", r.Status)
	}
	s.closeSemantic()
	if s.result.Failure != "embedded_without_consent" || s.result.Semantic.Requests != 1 {
		t.Fatalf("failure %q, semantic %+v", s.result.Failure, s.result.Semantic)
	}
	if s.result.Semantic.RSSMeasured || s.result.Semantic.RSSBeforeKiB != 0 || s.result.Semantic.RSSAfterKiB != 0 {
		t.Fatalf("a memory reading that failed is reported as %+v", s.result.Semantic)
	}
}

func TestSearchReportsMemoryOnlyWhenBothReadingsWereTaken(t *testing.T) {
	f, err := startFakeEmbeddings()
	if err != nil {
		t.Fatal(err)
	}
	s := &searchRun{
		result: &SearchResult{Semantic: &SearchSemantic{Status: "measured", RSSBeforeKiB: 100}},
		fake:   f, env: SearchEnv{RSS: func() int64 { return 250 }},
	}
	s.closeSemantic()
	sem := s.result.Semantic
	if !sem.RSSMeasured || sem.RSSBeforeKiB != 100 || sem.RSSAfterKiB != 250 || s.result.Failure != "" {
		t.Fatalf("semantic %+v, failure %q", sem, s.result.Failure)
	}
}

func consentStub(t *testing.T, baseURL string) *searchRun {
	t.Helper()
	admin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(map[string]any{"endpoint": map[string]string{"base_url": baseURL}})
		}
	}))
	t.Cleanup(admin.Close)
	c, _ := NewClient(admin.URL, false)
	return &searchRun{w: &World{Admin: c, Workspace: 1}, fake: &fakeEmbeddings{URL: "http://127.0.0.1:1"}, result: &SearchResult{}}
}

func TestSearchFailsWhenTheConsentNamesAnotherEndpoint(t *testing.T) {
	s := consentStub(t, "http://127.0.0.1:2")
	sem := &SearchSemantic{}
	if s.consent(context.Background(), sem, 7) || sem.Consented != 0 || s.result.Failure != "consent_endpoint_mismatch" {
		t.Fatalf("failure %q, semantic %+v", s.result.Failure, sem)
	}
	s = consentStub(t, "http://127.0.0.1:1")
	sem = &SearchSemantic{}
	if !s.consent(context.Background(), sem, 7) || sem.Consented != 1 || len(s.consented) != 1 || s.result.Failure != "" {
		t.Fatalf("failure %q, semantic %+v", s.result.Failure, sem)
	}
}

func TestSearchTurnsSemanticSearchOffAtTheEnd(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusInternalServerError} {
		var mu sync.Mutex
		var calls []string
		admin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			calls = append(calls, r.Method+" "+r.URL.Path)
			mu.Unlock()
			w.WriteHeader(status)
		}))
		c, _ := NewClient(admin.URL, false)
		s := &searchRun{w: &World{Admin: c, Workspace: 1}, account: 9, consented: []int64{7, 8}, result: &SearchResult{}}
		s.stopSemantic(context.Background())
		admin.Close()
		want := []string{
			"PUT /api/workspaces/1/spaces/7/search/embedding", "PUT /api/workspaces/1/spaces/8/search/embedding",
			"PUT /api/workspaces/1/search/settings", "DELETE /api/workspaces/1/providers/9",
		}
		if strings.Join(calls, ",") != strings.Join(want, ",") {
			t.Fatalf("calls %v", calls)
		}
		if failed := s.result.Failure == "semantic_teardown_failed"; failed != (status != http.StatusOK) {
			t.Fatalf("status %d, failure %q", status, s.result.Failure)
		}
	}
}

func TestSearchScenarioAgainstTheRealServer(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and starts the server")
	}
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("the go tool isn't installed")
	}
	bin := filepath.Join(t.TempDir(), "taskto")
	if out, err := exec.Command("go", "build", "-o", bin, "../../cmd/taskto").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	profile, _ := LookupProfile("smoke")
	profile.DocsPerSpace = 2
	results, err := Run(context.Background(), Config{
		Profile: profile, Seed: 3, Bin: bin, Clients: []int{1}, Duration: 600 * time.Millisecond, WriteRatio: 0.5,
		ReadyTimeout: time.Minute, Out: filepath.Join(t.TempDir(), "results.json"),
		Search: SearchConfig{Rungs: []int{12, 24}, CatchUp: 6, Spaces: 6, Readable: 2},
	}, os.Stderr)
	if err != nil {
		if results != nil && len(results.Scenarios) > 1 {
			raw, _ := json.Marshal(results.Scenarios[1].Search)
			t.Logf("search: %s", raw)
		}
		t.Fatal(err)
	}
	res := results.Scenarios[1].Search
	if res == nil || res.Failure != "" || len(res.Rungs) != 2 || len(res.Rungs[1].Levels) != 3 {
		t.Fatalf("search: %+v", res)
	}
	if res.Semantic == nil || res.Semantic.Status != "measured" || res.Semantic.Consented != 5 || res.Semantic.Inputs == 0 {
		t.Fatalf("semantic: %+v", res.Semantic)
	}
	if !res.Removal.Ran || res.Access.ResultsChecked == 0 || res.Access.Violations != 0 {
		t.Fatalf("access %+v removal %+v", res.Access, res.Removal)
	}
}

func embeddingStub(t *testing.T, pending []int) *searchRun {
	t.Helper()
	var reads atomic.Int64
	admin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := pending[min(int(reads.Add(1))-1, len(pending)-1)]
		_ = json.NewEncoder(w).Encode(map[string]int{"documents": 1000, "pending": n})
	}))
	t.Cleanup(admin.Close)
	c, _ := NewClient(admin.URL, false)
	return &searchRun{w: &World{Admin: c, Workspace: 1}, result: &SearchResult{}, baseline: 1000, indexTimeout: 600 * time.Millisecond}
}

func TestSearchRecordsHowFarEmbeddingGotWhenTheWaitTimesOut(t *testing.T) {
	s := embeddingStub(t, []int{900, 700, 400})
	sem := &SearchSemantic{}
	if s.awaitEmbedded(context.Background(), sem) {
		t.Fatal("a wait that never saw nothing pending finished")
	}
	if s.result.Failure != "index_timed_out" || sem.Status != "timed_out" || sem.EmbedMS < 600 {
		t.Fatalf("failure %q, semantic %+v", s.result.Failure, sem)
	}
	if sem.PendingStart == nil || sem.PendingEnd == nil || sem.Embedded == nil ||
		*sem.PendingStart != 900 || *sem.PendingEnd != 400 || *sem.Embedded != 500 {
		t.Fatalf("progress %v %v %v", sem.PendingStart, sem.PendingEnd, sem.Embedded)
	}
}

func TestSearchRecordsTheDocumentsEmbeddedWhenTheWaitEnds(t *testing.T) {
	s := embeddingStub(t, []int{300, 120, 0})
	sem := &SearchSemantic{}
	if !s.awaitEmbedded(context.Background(), sem) || s.result.Failure != "" || sem.Status != "" {
		t.Fatalf("failure %q, semantic %+v", s.result.Failure, sem)
	}
	if sem.PendingStart == nil || sem.PendingEnd == nil || sem.Embedded == nil ||
		*sem.PendingStart != 300 || *sem.PendingEnd != 0 || *sem.Embedded != 300 {
		t.Fatalf("progress %v %v %v", sem.PendingStart, sem.PendingEnd, sem.Embedded)
	}
}

func TestSearchLeavesProgressOutWhenTheStateCannotBeRead(t *testing.T) {
	admin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	t.Cleanup(admin.Close)
	c, _ := NewClient(admin.URL, false)
	s := &searchRun{w: &World{Admin: c, Workspace: 1}, result: &SearchResult{}, indexTimeout: 300 * time.Millisecond}
	sem := &SearchSemantic{}
	if s.awaitEmbedded(context.Background(), sem) || sem.Status != "timed_out" {
		t.Fatalf("semantic %+v", sem)
	}
	if sem.PendingStart != nil || sem.PendingEnd != nil || sem.Embedded != nil {
		t.Fatalf("an unread state is reported as %v %v %v", sem.PendingStart, sem.PendingEnd, sem.Embedded)
	}
}

func TestSearchLeavesTheEndOutWhenTheServerStopsAnsweringMidWait(t *testing.T) {
	var reads atomic.Int64
	admin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if reads.Add(1) > 2 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]int{"documents": 1000, "pending": 900})
	}))
	t.Cleanup(admin.Close)
	c, _ := NewClient(admin.URL, false)
	s := &searchRun{w: &World{Admin: c, Workspace: 1}, result: &SearchResult{}, baseline: 1000, indexTimeout: 600 * time.Millisecond}
	sem := &SearchSemantic{}
	if s.awaitEmbedded(context.Background(), sem) || sem.Status != "timed_out" || reads.Load() < 3 {
		t.Fatalf("%d reads, semantic %+v", reads.Load(), sem)
	}
	if sem.PendingStart == nil || *sem.PendingStart != 900 {
		t.Fatalf("pending at the start: %v", sem.PendingStart)
	}
	if sem.PendingEnd != nil || sem.Embedded != nil {
		t.Fatalf("an old reading is reported as the end: %d waiting, %d embedded", *sem.PendingEnd, *sem.Embedded)
	}
}
