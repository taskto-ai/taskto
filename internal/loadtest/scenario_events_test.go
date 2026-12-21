package loadtest

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/integrations/testprovider"
)

const fakeHookPath = "/hooks/0123456789abcdef0123456789abcdef"

type fakeIntegrations struct {
	mu            sync.Mutex
	noPublicURL   bool
	limitFirst    int
	pendingPolls  int
	dropAmount    int64
	repeatAmount  int64
	posts         int
	badSignatures int
	seen          map[string]bool
	stored        []hookEventView
}

func (f *fakeIntegrations) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	switch {
	case r.Method == "POST" && strings.HasSuffix(r.URL.Path, "/integrations"):
		if f.noPublicURL {
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"id":7,"webhook_url":null}`)
			return
		}
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"id":7,"webhook_url":"http://127.0.0.1`+fakeHookPath+`"}`)
	case r.Method == "POST" && r.URL.Path == fakeHookPath:
		f.hook(w, r)
	case r.Method == "GET" && strings.HasSuffix(r.URL.Path, "/events"):
		f.list(w, r)
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeIntegrations) hook(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.posts++
	if f.posts <= f.limitFirst {
		w.Header().Set("Retry-After", "0")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"code":"webhook_rate_limited"}`)
		return
	}
	stamp := strings.TrimPrefix(strings.SplitN(r.Header.Get(testprovider.SignatureHeader), ",", 2)[0], "t=")
	at, _ := strconv.ParseInt(stamp, 10, 64)
	if r.Header.Get(testprovider.SignatureHeader) != testprovider.Sign(testprovider.TestWebhookSecret, time.Unix(at, 0), body) {
		f.badSignatures++
		w.WriteHeader(http.StatusNotFound)
		return
	}
	var ev struct {
		ID   string `json:"id"`
		Data struct {
			Object struct {
				AmountTotal int64 `json:"amount_total"`
			} `json:"object"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &ev) != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if f.seen == nil {
		f.seen = map[string]bool{}
	}
	amount := ev.Data.Object.AmountTotal
	if !f.seen[ev.ID] && amount != f.dropAmount {
		f.seen[ev.ID] = true
		view := hookEventView{ID: int64(len(f.stored) + 1), State: "ignored", AmountMinor: amount, Attempts: 1, ReceivedAt: "2026-12-20T10:00:00.000Z"}
		processed := "2026-12-20T10:00:00.250Z"
		view.ProcessedAt = &processed
		if amount%7 == 0 {
			view.Attempts = 3
		}
		f.stored = append(f.stored, view)
		if amount == f.repeatAmount {
			again := view
			again.ID = int64(len(f.stored) + 1)
			f.stored = append(f.stored, again)
		}
	}
	w.WriteHeader(http.StatusOK)
}

func (f *fakeIntegrations) list(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if state := q.Get("state"); state != "" {
		out := []hookEventView{}
		if state == "pending" && f.pendingPolls > 0 {
			f.pendingPolls--
			out = append(out, hookEventView{ID: 1, State: "pending"})
		}
		_ = json.NewEncoder(w).Encode(hookEventList{Events: out})
		return
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	before, _ := strconv.ParseInt(q.Get("before"), 10, 64)
	page := hookEventList{Events: []hookEventView{}}
	for i := len(f.stored) - 1; i >= 0; i-- {
		if before > 0 && f.stored[i].ID >= before {
			continue
		}
		if len(page.Events) == limit {
			page.NextBefore = page.Events[limit-1].ID
			break
		}
		page.Events = append(page.Events, f.stored[i])
	}
	_ = json.NewEncoder(w).Encode(page)
}

func backlogAgainst(t *testing.T, f *fakeIntegrations, b WebhookBacklog) ScenarioResult {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	admin, err := NewClient(srv.URL, false)
	if err != nil {
		t.Fatal(err)
	}
	b.PollEvery = 5 * time.Millisecond
	return RunWebhookBacklog(context.Background(), admin, 1, b)
}

func TestBacklogIsStoredExactlyOnceDespiteDuplicateDeliveries(t *testing.T) {
	f := &fakeIntegrations{}
	result := backlogAgainst(t, f, WebhookBacklog{Events: 250, Seed: 3})
	e := result.Events
	if err := e.Err(); err != nil {
		t.Fatalf("%v: %+v", err, e)
	}
	if e.Accepted != 250 || e.Stored != 250 || e.DuplicatesSent != 2 || e.States["ignored"] != 250 {
		t.Fatalf("%+v", e)
	}
	if f.posts != 252 || f.badSignatures != 0 {
		t.Fatalf("posts %d, bad signatures %d", f.posts, f.badSignatures)
	}
	if e.RetriedEvents != 35 || e.ExtraAttempts != 70 || e.MaxAttempts != 3 {
		t.Fatalf("retries: %+v", e)
	}
	if e.ProcessP50US != 250000 || e.ProcessMaxUS != 250000 {
		t.Fatalf("latency: %+v", e)
	}
	level := result.Levels[0].Ops["webhook_post"]
	if level.Count != 252 || level.Errors != 0 {
		t.Fatalf("posts: %+v", level)
	}
}

func TestBacklogWaitsOutALimitAndSendsTheSameEventAgain(t *testing.T) {
	f := &fakeIntegrations{limitFirst: 3}
	result := backlogAgainst(t, f, WebhookBacklog{Events: 20})
	e := result.Events
	if err := e.Err(); err != nil {
		t.Fatalf("%v: %+v", err, e)
	}
	if e.RateLimited != 3 || e.Accepted != 20 || e.Stored != 20 {
		t.Fatalf("%+v", e)
	}
	if got := result.Levels[0].Ops["webhook_post"].Codes["webhook_rate_limited"]; got != 3 {
		t.Fatalf("codes %v", result.Levels[0].Ops["webhook_post"].Codes)
	}
}

func TestBacklogFailsOnALostEventAndOnARepeatedOne(t *testing.T) {
	lost := backlogAgainst(t, &fakeIntegrations{dropAmount: 5}, WebhookBacklog{Events: 10}).Events
	if lost.ExactlyOnce || lost.Missing != 1 || lost.Err() == nil {
		t.Fatalf("a lost event: %+v", lost)
	}
	repeated := backlogAgainst(t, &fakeIntegrations{repeatAmount: 4}, WebhookBacklog{Events: 10}).Events
	if repeated.ExactlyOnce || repeated.Repeated != 1 || repeated.Err() == nil {
		t.Fatalf("a repeated event: %+v", repeated)
	}
}

func TestBacklogWaitsForTheDrainAndGivesUp(t *testing.T) {
	f := &fakeIntegrations{pendingPolls: 4}
	e := backlogAgainst(t, f, WebhookBacklog{Events: 5}).Events
	if err := e.Err(); err != nil || f.pendingPolls != 0 {
		t.Fatalf("polls left %d: %v %+v", f.pendingPolls, err, e)
	}
	stuck := backlogAgainst(t, &fakeIntegrations{pendingPolls: 1 << 20}, WebhookBacklog{Events: 5, DrainTimeout: 60 * time.Millisecond}).Events
	if stuck.Failure != failureDrainTimedOut || stuck.Err() == nil {
		t.Fatalf("%+v", stuck)
	}
}

func TestBacklogWithoutAPublicURLIsReportedAndSendsNothing(t *testing.T) {
	f := &fakeIntegrations{noPublicURL: true}
	e := backlogAgainst(t, f, WebhookBacklog{Events: 10}).Events
	if e.Failure != failureNoPublicURL || f.posts != 0 || e.Err() == nil {
		t.Fatalf("%+v, %d posts", e, f.posts)
	}
}

func TestBacklogIsPacedUnderTheRoutesLimit(t *testing.T) {
	if got := defaultHookInterval * time.Duration(600); got < time.Minute {
		t.Fatalf("600 posts take %v, under the route's window of a minute", got)
	}
	f := &fakeIntegrations{}
	started := time.Now()
	backlogAgainst(t, f, WebhookBacklog{Events: 6, Interval: 20 * time.Millisecond})
	if elapsed := time.Since(started); elapsed < 100*time.Millisecond {
		t.Fatalf("6 posts at 20ms took %v", elapsed)
	}
}

func TestExactlyOnceCheckCountsEachKindOfDeviation(t *testing.T) {
	accepted := map[int64]int{1: 1, 2: 2, 3: 1, 4: 1}
	stored := []hookEventView{{AmountMinor: 1}, {AmountMinor: 2}, {AmountMinor: 2}, {AmountMinor: 4}, {AmountMinor: 9}}
	missing, repeated, unknown := CheckExactlyOnce(accepted, stored)
	if missing != 1 || repeated != 1 || unknown != 1 {
		t.Fatalf("missing %d repeated %d unknown %d", missing, repeated, unknown)
	}
}

func TestBacklogResultsHoldNoFreeText(t *testing.T) {
	e := backlogAgainst(t, &fakeIntegrations{}, WebhookBacklog{Events: 5}).Events
	raw, err := json.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	for _, free := range []string{"evt_", "cs_test", "whsec", "sk_test", "127.0.0.1", "hooks/"} {
		if strings.Contains(string(raw), free) {
			t.Fatalf("%q reached the results: %s", free, raw)
		}
	}
	if strings.Join(e.NotMeasured, ",") != "lease_lag,busy_errors" {
		t.Fatalf("not measured: %v", e.NotMeasured)
	}
}

func TestConfigRefusesABacklogOutOfRange(t *testing.T) {
	for _, n := range []int{-1, maxEventsRequest + 1} {
		if err := (Config{WebhookEvents: n}).Validate(); err == nil {
			t.Errorf("%d events were accepted", n)
		}
	}
	if err := (Config{WebhookEvents: 100000}).Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestTheBacklogGivesTheServerALoopbackPublicURLUnlessTheOperatorSetOne(t *testing.T) {
	if got := (Config{ServerFlags: []string{"-agent"}}).serverFlags(); len(got) != 1 {
		t.Fatalf("flags without a backlog: %v", got)
	}
	got := (Config{WebhookEvents: 1, ServerFlags: []string{"-agent"}}).serverFlags()
	if len(got) != 2 || got[0] != loopbackPublicURL {
		t.Fatalf("flags: %v", got)
	}
	own := (Config{WebhookEvents: 1, ServerFlags: []string{"--public-url=http://localhost"}}).serverFlags()
	if len(own) != 1 {
		t.Fatalf("flags: %v", own)
	}
}
