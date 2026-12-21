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
	allowed map[int64]bool
	leak    bool
	removed *atomic.Bool
	stale   bool
	space0  int64
}

func (u stubUser) hides(id int64) bool { return id == u.space0 && u.removed.Load() && !u.stale }

func (u stubUser) handler(ids []int64) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/workspaces/1/search", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("q")
		var out []map[string]int64
		if rest, ok := strings.CutPrefix(q, "lsmark"); ok {
			i, _ := strconv.Atoi(strings.TrimSuffix(rest, "x"))
			if id := ids[i]; (u.allowed[id] || u.leak) && !u.hides(id) {
				out = append(out, map[string]int64{"space_id": id})
			}
		} else if u.leak {
			out = append(out, map[string]int64{"space_id": ids[len(ids)-1] + 1})
		} else {
			for id := range u.allowed {
				if !u.hides(id) {
					out = append(out, map[string]int64{"space_id": id})
					break
				}
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"results": out})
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

func stubbedSearch(t *testing.T, leak, stale bool) *searchRun {
	t.Helper()
	ids := []int64{100, 101, 102, 103}
	removed := &atomic.Bool{}
	admin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			removed.Store(true)
		}
	}))
	t.Cleanup(admin.Close)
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
	}
	for _, set := range sets {
		s.users = append(s.users, client(stubUser{allowed: set, leak: leak, removed: removed}))
	}
	s.removed = client(stubUser{allowed: map[int64]bool{100: true, 101: true}, leak: leak, stale: stale, removed: removed, space0: 100})
	return s
}

func runStubbedSearch(t *testing.T, leak bool) *SearchResult {
	s := stubbedSearch(t, leak, false)
	s.level(context.Background(), 4, s.removeMidRun)
	s.finish(context.Background())
	return s.result
}

func TestSearchPassesWhenEveryResultIsReadable(t *testing.T) {
	res := runStubbedSearch(t, false)
	if err := res.Err(); err != nil {
		t.Fatalf("%v: %+v %+v", err, res.Access, res.Removal)
	}
	a := res.Access
	if a.ResultsChecked == 0 || a.Denied == 0 || a.Controls == 0 || a.Violations != 0 || !res.Removal.Ran || res.Removal.BeforeHits == 0 {
		t.Fatalf("access %+v removal %+v", a, res.Removal)
	}
}

func TestSearchFailsTheRunOnAResultOfAnotherSpace(t *testing.T) {
	res := runStubbedSearch(t, true)
	if res.Access.Violations == 0 || res.Failure != "leak" || !errors.Is(res.Err(), ErrSearch) {
		t.Fatalf("failure %q, access %+v", res.Failure, res.Access)
	}
}

func TestSearchFailsTheRunWhenARemovedMemberStillGetsTheSpace(t *testing.T) {
	s := stubbedSearch(t, false, true)
	s.level(context.Background(), 2, s.removeMidRun)
	s.finish(context.Background())
	if s.result.Failure != "removal_leak" || s.result.Removal.Leaks == 0 {
		t.Fatalf("failure %q, removal %+v", s.result.Failure, s.result.Removal)
	}
}

func TestSearchFailsWhenTheRemovalNeverRan(t *testing.T) {
	s := stubbedSearch(t, false, false)
	s.level(context.Background(), 2, nil)
	s.finish(context.Background())
	if s.result.Failure != "removal_not_run" {
		t.Fatalf("failure %q", s.result.Failure)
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
