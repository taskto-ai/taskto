package loadtest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestGeneratorIsDeterministic(t *testing.T) {
	p, _ := LookupProfile("small")
	a, b := Generate(p, 7), Generate(p, 7)
	if !reflect.DeepEqual(a, b) {
		t.Fatal("the same seed gave different plans")
	}
	if a.Spaces[0].Docs[0].Body() != b.Spaces[0].Docs[0].Body() {
		t.Fatal("the same seed gave different document text")
	}
	if reflect.DeepEqual(a, Generate(p, 8)) {
		t.Fatal("another seed gave the same plan")
	}
}

func TestGeneratorSizesFollowTheDistribution(t *testing.T) {
	p, _ := LookupProfile("small")
	var small, total int
	for _, space := range Generate(p, 1).Spaces {
		for _, d := range space.Docs {
			total++
			if d.Size < 2048 {
				small++
			}
			if body := d.Body(); len(body) != d.Size {
				t.Fatalf("a document of %d bytes has %d", d.Size, len(body))
			}
		}
	}
	if share := float64(small) / float64(total); share < 0.4 || share > 0.8 {
		t.Fatalf("%.2f of documents are under 2 KiB, want about 0.6", share)
	}
}

func TestEveryProfileGivesEveryUserASpaceWithAWriter(t *testing.T) {
	for _, name := range ProfileNames() {
		p, _ := LookupProfile(name)
		plan := Generate(p, 1)
		editor := make([]bool, len(plan.Users))
		for _, space := range plan.Spaces {
			for _, m := range space.Members {
				editor[m.User] = editor[m.User] || m.Role == "editor"
			}
		}
		for user, ok := range editor {
			if !ok {
				t.Fatalf("profile %s: user %d edits no space", name, user)
			}
		}
	}
}

func TestPercentile(t *testing.T) {
	var sorted []time.Duration
	for i := 1; i <= 100; i++ {
		sorted = append(sorted, time.Duration(i)*time.Millisecond)
	}
	for p, want := range map[float64]time.Duration{50: 50, 95: 95, 99: 99, 100: 100, 0: 1} {
		if got := Percentile(sorted, p); got != want*time.Millisecond {
			t.Errorf("p%v = %v, want %vms", p, got, want)
		}
	}
	if Percentile(nil, 50) != 0 {
		t.Error("an empty list has no percentile")
	}
}

func TestSummarizeCountsErrorCodes(t *testing.T) {
	ops := []Op{
		{Kind: "read", Elapsed: time.Millisecond, Status: 200},
		{Kind: "read", Elapsed: 3 * time.Millisecond, Status: 507, Code: "quota_user"},
		{Kind: "read", Elapsed: 2 * time.Millisecond, Status: 0, Code: "timeout"},
	}
	stats := Summarize(ops, time.Second)
	if stats.Count != 3 || stats.Errors != 2 || stats.Codes["quota_user"] != 1 || stats.Codes["timeout"] != 1 {
		t.Fatalf("stats: %+v", stats)
	}
	if stats.P50US != 2000 || stats.MaxUS != 3000 || stats.PerSecond != 3 {
		t.Fatalf("stats: %+v", stats)
	}
}

func TestResultsHoldNoFreeText(t *testing.T) {
	if got := CleanCode("jane@example.com failed"); got != "other" {
		t.Fatalf("an error text became the code %q", got)
	}
	names, err := ServerFlagNames([]string{"-search-vector-cache=/Users/jane/secret", "--agent"})
	if err != nil || len(names) != 2 || names[0] != "-search-vector-cache" || names[1] != "-agent" {
		t.Fatalf("names %v, err %v", names, err)
	}
	hardware := ReadHardware(t.TempDir(), "dev", "/tmp/not-a-commit", append(names, "-x=/etc/passwd", "jane@example.com"))
	results := &Results{
		Format:   ResultsFormat,
		Hardware: hardware,
		Server:   ServerResult{StartFailure: (&StartError{Reason: "exited_before_listening"}).Reason},
		Scenarios: []ScenarioResult{{Name: "documents_mix", Levels: []LevelResult{{Clients: 1, Ops: map[string]OpStats{
			"read": Summarize([]Op{{Kind: "read", Status: 500, Code: CleanCode("bob@example.com")}}, time.Second),
		}}}}},
	}
	raw, err := json.Marshal(results)
	if err != nil {
		t.Fatal(err)
	}
	for _, free := range []string{"@", "bob", "jane", "secret", "/Users", "passwd", "/tmp", "not-a-commit"} {
		if strings.Contains(string(raw), free) {
			t.Fatalf("%q reached the results: %s", free, raw)
		}
	}
	for _, field := range append([]string{hardware.Commit}, hardware.Settings...) {
		if strings.ContainsAny(field, "/=@ ") {
			t.Fatalf("free text in %q", field)
		}
	}
	if hardware.Settings[2] != "other" || hardware.Settings[3] != "other" {
		t.Fatalf("settings %v", hardware.Settings)
	}
}

func TestServerFlagsRefuseWhatTheToolOwns(t *testing.T) {
	for _, flag := range []string{"-addr=0.0.0.0:80", "-data-dir=/x", "-insecure-cookies", "--addr=:1", "search", "-Bad", "---x", "-"} {
		if _, err := ServerFlagNames([]string{flag}); err == nil {
			t.Errorf("%q was accepted", flag)
		}
	}
}

func TestConfigRefusesWhatIsNotHexAsACommit(t *testing.T) {
	for _, commit := range []string{"/tmp/x", "ABCDEF1", "abc", "abcdef1 ", "abcdefg"} {
		if err := (Config{Commit: commit}).Validate(); err == nil {
			t.Errorf("commit %q was accepted", commit)
		}
	}
	if err := (Config{Commit: "0123456789ab"}).Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestURLModeNeedsEveryGuard(t *testing.T) {
	ok := Config{URL: "http://127.0.0.1:8080", CredentialsFile: "c", Workspace: 1, AllowSyntheticWrites: true}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	for name, mutate := range map[string]func(*Config){
		"no credentials":          func(c *Config) { c.CredentialsFile = "" },
		"no workspace":            func(c *Config) { c.Workspace = 0 },
		"no allow":                func(c *Config) { c.AllowSyntheticWrites = false },
		"server flag":             func(c *Config) { c.ServerFlags = []string{"-agent"} },
		"bad scheme":              func(c *Config) { c.URL = "ftp://127.0.0.1" },
		"remote, no confirmation": func(c *Config) { c.URL = "https://example.com:8443" },
		"remote, wrong confirmation": func(c *Config) {
			c.URL, c.ConfirmTarget = "https://example.com:8443", "example.com"
		},
	} {
		c := ok
		mutate(&c)
		if err := c.Validate(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	remote := ok
	remote.URL, remote.ConfirmTarget = "https://example.com:8443", "example.com:8443"
	if err := remote.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := (Config{CredentialsFile: "c"}).Validate(); err == nil {
		t.Fatal("-credentials-file without -url was accepted")
	}
}

func TestCredentialsFileMustBePrivate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "credentials")
	if err := os.WriteFile(path, []byte("a@load.invalid\nsecret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if email, password, err := readCredentials(path); err != nil || email != "a@load.invalid" || password != "secret" {
		t.Fatalf("%q %q %v", email, password, err)
	}
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}
	if _, _, err := readCredentials(path); err == nil {
		t.Fatal("a credentials file readable by its group was accepted")
	}
}

func TestStartFailureIsAClosedReason(t *testing.T) {
	_, err := StartServer(context.Background(), StartOptions{Bin: filepath.Join(t.TempDir(), "missing")})
	var failed *StartError
	if !errors.As(err, &failed) || failed.Reason != "binary_missing" {
		t.Fatalf("err %v", err)
	}
	if strings.Contains(err.Error(), t.TempDir()) {
		t.Fatalf("the error holds a path: %v", err)
	}
}

func TestClientRefusesAnAddressOffLoopback(t *testing.T) {
	if _, err := NewClient("http://203.0.113.5:8080", false); err == nil {
		t.Fatal("a non-loopback address was accepted without -url")
	}
	if _, err := NewClient("http://127.0.0.1:8080", false); err != nil {
		t.Fatal(err)
	}
	if _, err := NewClient("http://203.0.113.5:8080", true); err != nil {
		t.Fatal(err)
	}
}

func TestWaitReadyWaitsAndReportsTheFailedTasks(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if calls.Add(1) < 3 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"ready":false,"warming":["storage_counters"],"failed":[]}`))
			return
		}
		_, _ = w.Write([]byte(`{"ready":true,"warming":[],"failed":["search_sync"]}`))
	}))
	defer srv.Close()
	c, err := NewClient(srv.URL, false)
	if err != nil {
		t.Fatal(err)
	}
	ready, err := WaitReady(context.Background(), c, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 3 || len(ready.Failed) != 1 || ready.Failed[0] != "search_sync" {
		t.Fatalf("calls %d, ready %+v", calls.Load(), ready)
	}
}

func TestWaitReadyGivesUp(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	c, _ := NewClient(srv.URL, false)
	if _, err := WaitReady(context.Background(), c, 300*time.Millisecond); err == nil {
		t.Fatal("a server that never became ready was accepted")
	}
}

func probeAgainst(t *testing.T, handler http.HandlerFunc) *Probe {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	c, err := NewClient(srv.URL, false)
	if err != nil {
		t.Fatal(err)
	}
	w := &World{Admin: c, Workspace: 1}
	return &Probe{World: w, Outsider: &Actor{Client: c}, Shared: 2, Private: 3, Other: 4}
}

func TestProbeCountsEveryLeak(t *testing.T) {
	p := probeAgainst(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"results":[{"space_id":2}]}`))
	})
	p.Round(context.Background())
	if got := p.Result(); got.Violations != got.Attempts || got.Attempts < 8 {
		t.Fatalf("a server that leaks everything gave %+v", got)
	}
}

func TestProbeAcceptsRefusals(t *testing.T) {
	p := probeAgainst(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/search") && !strings.Contains(r.URL.Path, "/spaces/") {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"results":[]}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	})
	p.Round(context.Background())
	if got := p.Result(); got.Violations != 0 || got.Unexpected != 0 || got.Attempts < 8 || got.Denied != got.Attempts || got.Err() != nil {
		t.Fatalf("a server that refuses everything gave %+v", got)
	}
}

func TestProbeCountsAnythingButARefusalAsUnexpected(t *testing.T) {
	for _, status := range []int{http.StatusBadRequest, http.StatusInternalServerError, http.StatusUnauthorized} {
		p := probeAgainst(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) })
		p.Round(context.Background())
		got := p.Result()
		if got.Denied != 0 || got.Unexpected == 0 || !errors.Is(got.Err(), ErrIsolationUnexpected) {
			t.Fatalf("status %d gave %+v", status, got)
		}
	}
	srv := httptest.NewServer(http.NotFoundHandler())
	c, _ := NewClient(srv.URL, false)
	srv.Close()
	p := &Probe{World: &World{Admin: c, Workspace: 1}, Outsider: &Actor{Client: c}, Shared: 2, Private: 3}
	p.Round(context.Background())
	if got := p.Result(); got.Unexpected == 0 || got.Err() == nil {
		t.Fatalf("a server that is down gave %+v", got)
	}
}

func TestProbeKeepsTheKindOfEachUnexpectedAnswer(t *testing.T) {
	cases := map[string]struct {
		handler http.HandlerFunc
		kind    string
		timeout time.Duration
	}{
		"an API code": {handler: func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":"busy","code":"busy_retry"}`))
		}, kind: "busy_retry"},
		"a status with no code": {handler: func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusBadGateway) }, kind: "http_502"},
		"a code without a code's shape": {handler: func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"code":"/data/space 1/secret.md"}`))
		}, kind: "other"},
		"a timeout": {handler: func(w http.ResponseWriter, r *http.Request) { time.Sleep(200 * time.Millisecond) }, kind: "timeout", timeout: 50 * time.Millisecond},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			p := probeAgainst(t, c.handler)
			if c.timeout > 0 {
				p.Outsider.Client.http.Timeout = c.timeout
			}
			p.Round(context.Background())
			got := p.Result()
			if got.Unexpected == 0 || got.Unexpected != got.Attempts || len(got.UnexpectedCodes) != 1 || got.UnexpectedCodes[c.kind] != got.Unexpected {
				t.Fatalf("want every attempt as %s, got %+v", c.kind, got)
			}
		})
	}
	srv := httptest.NewServer(http.NotFoundHandler())
	c, _ := NewClient(srv.URL, false)
	srv.Close()
	p := &Probe{World: &World{Admin: c, Workspace: 1}, Outsider: &Actor{Client: c}, Shared: 2, Private: 3}
	p.Round(context.Background())
	if got := p.Result(); got.UnexpectedCodes["network"] != got.Unexpected || got.Unexpected == 0 {
		t.Fatalf("a server that is down gave %+v", got)
	}
	if got := probeAgainst(t, http.NotFoundHandler().ServeHTTP).Result(); got.UnexpectedCodes == nil {
		t.Fatal("a probe with no unexpected answer has no unexpected_codes object")
	}
}

func TestProbeNeverCountsASearchItCouldNotReadAsDenied(t *testing.T) {
	for name, c := range map[string]struct {
		body string
		want IsolationResult
	}{
		"not JSON":                    {`<html>`, IsolationResult{Unexpected: 1, UnexpectedCodes: map[string]int64{"decode": 1}}},
		"cut short":                   {`{"results":[{"space_id":2`, IsolationResult{Unexpected: 1, UnexpectedCodes: map[string]int64{"decode": 1}}},
		"another shape":               {`{"results":"none"}`, IsolationResult{Unexpected: 1, UnexpectedCodes: map[string]int64{"decode": 1}}},
		"a result of another shape":   {`{"results":[{"space_id":"2"}]}`, IsolationResult{Violations: 1, UnexpectedCodes: map[string]int64{}}},
		"a search that finds nothing": {`{"results":[]}`, IsolationResult{Denied: 1, UnexpectedCodes: map[string]int64{}}},
	} {
		t.Run(name, func(t *testing.T) {
			p := probeAgainst(t, func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/search") && !strings.Contains(r.URL.Path, "/spaces/") {
					_, _ = w.Write([]byte(c.body))
					return
				}
				w.WriteHeader(http.StatusNotFound)
			})
			p.Round(context.Background())
			got := p.Result()
			c.want.Attempts = got.Attempts
			c.want.Denied += got.Attempts - 1
			if got.Attempts < 7 || !reflect.DeepEqual(got, c.want) {
				t.Fatalf("got %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestAReplysCodeWithoutACodesShapeIsOther(t *testing.T) {
	p := probeAgainst(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"code":"/data/space 1/secret.md"}`))
	})
	c := p.Outsider.Client
	for name, reply := range map[string]Reply{
		"Do":   c.Do(context.Background(), "GET", "/", nil, nil),
		"Open": c.Open(context.Background(), "/"),
	} {
		if reply.Status != http.StatusInternalServerError || reply.Code != "other" {
			t.Errorf("%s gave %+v", name, reply)
		}
	}
}

func TestUnexpectedKindHasTheShapeOfACode(t *testing.T) {
	for reply, want := range map[Reply]string{
		{Status: 0, Code: "timeout"}:            "timeout",
		{Status: 0, Code: "network"}:            "network",
		{Status: 0}:                             "network",
		{Status: 500, Code: "internal"}:         "internal",
		{Status: 500, Code: "http_500"}:         "http_500",
		{Status: 302}:                           "http_302",
		{Status: 500, Code: "a path/with text"}: "other",
	} {
		if got := UnexpectedKind(reply); got != want {
			t.Errorf("%+v: %q, want %q", reply, got, want)
		}
	}
}

func TestProbeThatMadeNoAttemptFails(t *testing.T) {
	if err := (IsolationResult{}).Err(); !errors.Is(err, ErrIsolationInert) {
		t.Fatalf("err %v", err)
	}
	if err := (IsolationResult{Attempts: 3, Violations: 1}).Err(); !errors.Is(err, ErrIsolation) {
		t.Fatalf("err %v", err)
	}
}

func TestALeakIsReportedBeforeAnUnexpectedAnswer(t *testing.T) {
	r := IsolationResult{Attempts: 3, Denied: 1, Violations: 1, Unexpected: 1, UnexpectedCodes: map[string]int64{"timeout": 1}}
	if err := r.Err(); !errors.Is(err, ErrIsolation) {
		t.Fatalf("err %v", err)
	}
}

func TestProbeIgnoresAttemptsCutOffByShutdown(t *testing.T) {
	p := probeAgainst(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNotFound) })
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	p.Round(ctx)
	if got := p.Result(); got.Attempts != 0 || got.Unexpected != 0 {
		t.Fatalf("a canceled round counted: %+v", got)
	}
}

func TestAwaitControlsWaitsForTheIndexAndGivesUp(t *testing.T) {
	var searches atomic.Int32
	handler := func(ready int32) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			if strings.HasSuffix(r.URL.Path, "/search") {
				if searches.Add(1) < ready {
					_, _ = w.Write([]byte(`{"results":[]}`))
					return
				}
				_, _ = w.Write([]byte(`{"results":[{"space_id":2}]}`))
				return
			}
			_, _ = w.Write([]byte(`{}`))
		}
	}
	p := probeAgainst(t, handler(3))
	p.Owner = &Actor{Client: p.Outsider.Client}
	if err := p.AwaitControls(context.Background(), 10*time.Second); err != nil || searches.Load() < 3 {
		t.Fatalf("err %v after %d searches", err, searches.Load())
	}
	never := probeAgainst(t, handler(1<<30))
	never.Owner = &Actor{Client: never.Outsider.Client}
	if err := never.AwaitControls(context.Background(), 600*time.Millisecond); !errors.Is(err, ErrProbeControls) {
		t.Fatalf("err %v", err)
	}
	missing := probeAgainst(t, func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNotFound) })
	missing.Owner = &Actor{Client: missing.Outsider.Client}
	if err := missing.AwaitControls(context.Background(), 600*time.Millisecond); !errors.Is(err, ErrProbeControls) {
		t.Fatalf("err %v", err)
	}
}

func TestTheHarnessDrivesTheHTTPAPIOnly(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("the go tool isn't installed")
	}
	out, err := exec.Command("go", "list", "-deps", "-f", "{{.ImportPath}}", ".").CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, out)
	}
	for _, dep := range strings.Fields(string(out)) {
		for _, forbidden := range []string{"internal/server", "internal/db", "internal/knowledge", "internal/auth"} {
			if strings.HasSuffix(dep, "taskto/"+forbidden) {
				t.Errorf("the harness imports %s", dep)
			}
		}
	}
}

func TestRunAgainstTheRealServer(t *testing.T) {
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
	profile.DocsPerSpace = 4
	out := filepath.Join(t.TempDir(), "results.json")
	results, err := Run(context.Background(), Config{
		Profile: profile, Seed: 3, Bin: bin, Clients: []int{1, 4}, Duration: 400 * time.Millisecond,
		WriteRatio: 0.5, ReadyTimeout: time.Minute, Out: out, WebhookEvents: 250, WebhookInterval: 2 * time.Millisecond,
	}, os.Stderr)
	if err != nil {
		t.Fatal(err)
	}
	if len(results.Scenarios) != 2 || results.Scenarios[1].Name != "webhook_events" {
		t.Fatalf("scenarios: %+v", results.Scenarios)
	}
	if events := results.Scenarios[1].Events; !events.ExactlyOnce || events.Stored != 250 || events.Accepted != 250 || events.NotAccepted != 0 ||
		events.Failed != 0 || events.States["ignored"] != 250 || len(events.States) != 1 || !events.IntegrationGone {
		t.Fatalf("webhook backlog: %+v", events)
	}
	if results.Isolation.Attempts == 0 || results.Isolation.Denied == 0 || results.Isolation.Violations != 0 || results.Isolation.Unexpected != 0 {
		t.Fatalf("isolation: %+v", results.Isolation)
	}
	levels := results.Scenarios[0].Levels
	if len(levels) != 2 || levels[1].Clients != 4 || levels[0].Ops["read"].Count == 0 || levels[0].Ops["write"].Count == 0 {
		t.Fatalf("levels: %+v", levels)
	}
	for _, level := range levels {
		for kind, stats := range level.Ops {
			if stats.Errors != 0 {
				t.Errorf("%d clients, %s: %d errors %v", level.Clients, kind, stats.Errors, stats.Codes)
			}
		}
	}
	if _, err := os.Stat(out); err != nil {
		t.Fatal(err)
	}
}

func TestHardwareFieldsMatchWhatMakeBenchRecords(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("bench-env.sh is a shell script")
	}
	out, err := exec.Command("sh", "../../.github/scripts/bench-env.sh").Output()
	if err != nil {
		t.Skipf("bench-env.sh doesn't run here: %v", err)
	}
	bench := map[string]string{}
	for _, line := range strings.Split(string(out), "\n") {
		if key, value, ok := strings.Cut(strings.TrimSpace(line), ":"); ok && value != "" {
			bench[key] = strings.TrimSpace(value)
		}
	}
	if len(bench) != 6 {
		t.Fatalf("bench-env.sh printed %v", bench)
	}
	raw, err := json.Marshal(ReadHardware(t.TempDir(), "dev", "", nil))
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	for key := range bench {
		if _, ok := fields[key]; !ok {
			t.Errorf("the results' hardware has no %q, which make bench records", key)
		}
	}
	for _, key := range []string{"cpu", "memory", "os"} {
		if fields[key] != CleanText(bench[key]) {
			t.Errorf("%s: results %v, make bench %q, which the results keep as %q", key, fields[key], bench[key], CleanText(bench[key]))
		}
	}
	if got := fmt.Sprint(fields["cpus"]); got != bench["cpus"] {
		t.Errorf("cpus: results %s, make bench %q", got, bench["cpus"])
	}
	if goVersion, _ := fields["go"].(string); !strings.HasPrefix(goVersion, "go") || !strings.Contains(goVersion, " ") {
		t.Errorf("go: %q is not the form of `go version` without its prefix", goVersion)
	}
}
