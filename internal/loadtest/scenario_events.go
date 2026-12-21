package loadtest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/integrations/testprovider"
)

const (
	webhookPerMinute  = 540
	duplicateEvery    = 100
	senderChunk       = 1000
	eventsPage        = 100
	maxRateRetries    = 20
	maxEventsRequest  = 1_000_000
	defaultDrainLimit = 30 * time.Minute
	defaultPollEvery  = time.Second
	defaultRetryWait  = time.Second
	sendSlack         = 5 * time.Minute
	cleanupLimit      = time.Minute
	eventTimeFormat   = "2006-01-02T15:04:05.000Z"
)

const (
	failureNoPublicURL    = "no_public_url"
	failureCreate         = "integration_create_failed"
	failureList           = "events_list_failed"
	failureDrainTimedOut  = "drain_timed_out"
	failureSendTimedOut   = "send_timed_out"
	failureNotAccepted    = "events_not_accepted"
	failureNameTaken      = string(apierr.CodeIntegrationNameTaken)
	failureSecretReused   = string(apierr.CodeIntegrationWebhookSecretReused)
	notMeasuredLeaseLag   = "lease_lag"
	notMeasuredBusyErrors = "busy_errors"
	notMeasuredLatency    = "process_latency"
)

var defaultHookInterval = time.Minute / webhookPerMinute

type WebhookBacklog struct {
	Events       int
	Interval     time.Duration
	PollEvery    time.Duration
	DrainTimeout time.Duration
	SendTimeout  time.Duration
	RetryWait    time.Duration
	Seed         uint64
}

func (b WebhookBacklog) sendLimit() time.Duration {
	if b.SendTimeout > 0 {
		return b.SendTimeout
	}
	return 2*time.Duration(b.Events)*max(b.Interval, defaultHookInterval) + sendSlack
}

type EventsResult struct {
	Requested         int            `json:"requested"`
	Accepted          int            `json:"accepted"`
	NotAccepted       int            `json:"not_accepted"`
	Unanswered        int            `json:"unanswered"`
	DuplicatesSent    int            `json:"duplicates_sent"`
	RateLimited       int            `json:"rate_limited"`
	Stored            int            `json:"stored"`
	States            map[string]int `json:"states"`
	Missing           int            `json:"missing"`
	Repeated          int            `json:"repeated"`
	Unknown           int            `json:"unknown"`
	Undrained         int            `json:"undrained"`
	Failed            int            `json:"failed"`
	ExactlyOnce       bool           `json:"exactly_once"`
	SendMS            int64          `json:"send_ms"`
	DrainMS           int64          `json:"drain_ms"`
	DrainAfterSendMS  int64          `json:"drain_after_send_ms"`
	RetriedEvents     int            `json:"retried_events"`
	ExtraAttempts     int            `json:"extra_attempts"`
	MaxAttempts       int            `json:"max_attempts"`
	ProcessP50US      int64          `json:"process_p50_us"`
	ProcessP95US      int64          `json:"process_p95_us"`
	ProcessMaxUS      int64          `json:"process_max_us"`
	LatencyUnparsed   int            `json:"latency_unparsed"`
	NotMeasured       []string       `json:"not_measured"`
	IntegrationGone   bool           `json:"integration_removed"`
	Failure           string         `json:"failure,omitempty"`
	PostsPerMinuteCap int            `json:"posts_per_minute_cap"`
}

func (e *EventsResult) Err() error {
	switch {
	case e == nil:
		return nil
	case e.Failure != "":
		return fmt.Errorf("the webhook backlog scenario did not run to its end: %s", e.Failure)
	case !e.ExactlyOnce:
		return fmt.Errorf("the webhook backlog was not applied exactly once: %d not accepted, %d missing, %d repeated, %d unknown, %d undrained, %d failed", e.NotAccepted, e.Missing, e.Repeated, e.Unknown, e.Undrained, e.Failed)
	}
	return nil
}

type hookEventView struct {
	ID          int64   `json:"id"`
	State       string  `json:"state"`
	AmountMinor int64   `json:"amount_minor"`
	Attempts    int     `json:"attempts"`
	ReceivedAt  string  `json:"received_at"`
	ProcessedAt *string `json:"processed_at"`
}

type hookEventList struct {
	Events     []hookEventView `json:"events"`
	NextBefore int64           `json:"next_before"`
}

func CheckExactlyOnce(accepted map[int64]int, unanswered map[int64]bool, stored []hookEventView) (missing, repeated, unknown int) {
	indexes := make([]int64, 0, len(stored))
	for _, ev := range stored {
		indexes = append(indexes, ev.AmountMinor)
	}
	return checkIndexesExactlyOnce(accepted, unanswered, indexes)
}

func checkIndexesExactlyOnce(accepted map[int64]int, unanswered map[int64]bool, stored []int64) (missing, repeated, unknown int) {
	seen := map[int64]int{}
	for _, index := range stored {
		seen[index]++
	}
	for index := range accepted {
		switch n := seen[index]; {
		case n == 0:
			missing++
		case n > 1:
			repeated++
		}
	}
	for index := range seen {
		if _, ok := accepted[index]; !ok && !unanswered[index] {
			unknown++
		}
	}
	return missing, repeated, unknown
}

func (e *EventsResult) fail(code string) {
	if e.Failure == "" {
		e.Failure = code
	}
}

func RunWebhookBacklog(ctx context.Context, admin *Client, workspace int64, b WebhookBacklog) ScenarioResult {
	result := ScenarioResult{Name: "webhook_events", Levels: []LevelResult{}}
	events := &EventsResult{
		Requested: b.Events, States: map[string]int{}, PostsPerMinuteCap: webhookPerMinute,
		NotMeasured: []string{notMeasuredLeaseLag, notMeasuredBusyErrors},
	}
	result.Events = events
	if b.PollEvery <= 0 {
		b.PollEvery = defaultPollEvery
	}
	if b.DrainTimeout <= 0 {
		b.DrainTimeout = defaultDrainLimit
	}
	if b.RetryWait <= 0 {
		b.RetryWait = defaultRetryWait
	}
	made, failure := createStripeIntegration(ctx, admin, workspace)
	if failure != "" {
		events.Failure = failure
		return result
	}
	defer func() { events.IntegrationGone = removeIntegration(ctx, admin, workspace, made.id) }()
	eventsPath := fmt.Sprintf("/api/workspaces/%d/integrations/%d/events", workspace, made.id)

	start := time.Now()
	sendCtx, stopSending := context.WithTimeout(ctx, b.sendLimit())
	run := sendBacklog(sendCtx, admin, made, b)
	timedOut := sendCtx.Err() != nil && ctx.Err() == nil && len(run.accepted) < b.Events
	stopSending()
	events.SendMS = time.Since(start).Milliseconds()
	events.Accepted, events.DuplicatesSent, events.RateLimited = len(run.accepted), run.duplicates, run.rateLimited
	events.NotAccepted = b.Events - events.Accepted
	for amount := range run.unanswered {
		if _, ok := run.accepted[amount]; ok {
			delete(run.unanswered, amount)
		}
	}
	events.Unanswered = len(run.unanswered)
	if timedOut {
		events.fail(failureSendTimedOut)
	}
	result.Levels = append(result.Levels, LevelResult{
		Clients: 1, DurationMS: events.SendMS, Ops: map[string]OpStats{"webhook_post": Summarize(run.ops, time.Since(start))},
	})
	sentAt := time.Now()

	drained := awaitDrain(ctx, admin, eventsPath, b.PollEvery, b.DrainTimeout)
	events.DrainMS = time.Since(start).Milliseconds()
	events.DrainAfterSendMS = time.Since(sentAt).Milliseconds()
	stored, err := listEvents(ctx, admin, eventsPath)
	if err != nil {
		events.fail(failureList)
		return result
	}
	summarizeStored(events, run, stored)
	if !drained && events.Undrained == 0 {
		events.fail(failureDrainTimedOut)
	}
	if events.NotAccepted > 0 {
		events.fail(failureNotAccepted)
	}
	events.ExactlyOnce = events.Failure == "" && events.NotAccepted == 0 && events.Missing == 0 && events.Repeated == 0 &&
		events.Unknown == 0 && events.Undrained == 0 && events.Failed == 0
	return result
}

func removeIntegration(ctx context.Context, admin *Client, workspace, id int64) bool {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupLimit)
	defer cancel()
	return admin.Do(ctx, "DELETE", fmt.Sprintf("/api/workspaces/%d/integrations/%d", workspace, id), nil, nil).OK()
}

func summarizeStored(events *EventsResult, run backlogRun, stored []hookEventView) {
	events.Stored = len(stored)
	events.Missing, events.Repeated, events.Unknown = CheckExactlyOnce(run.accepted, run.unanswered, stored)
	var latencies []time.Duration
	for _, ev := range stored {
		events.States[CleanCode(ev.State)]++
		switch ev.State {
		case "pending", "running":
			events.Undrained++
		case "failed":
			events.Failed++
		}
		if ev.Attempts > 1 {
			events.RetriedEvents++
			events.ExtraAttempts += ev.Attempts - 1
		}
		events.MaxAttempts = max(events.MaxAttempts, ev.Attempts)
		if ev.ProcessedAt == nil {
			continue
		}
		received, errR := time.Parse(eventTimeFormat, ev.ReceivedAt)
		processed, errP := time.Parse(eventTimeFormat, *ev.ProcessedAt)
		if errR != nil || errP != nil {
			events.LatencyUnparsed++
			continue
		}
		latencies = append(latencies, max(processed.Sub(received), 0))
	}
	if len(latencies) == 0 {
		events.NotMeasured = append(events.NotMeasured, notMeasuredLatency)
		return
	}
	slices.Sort(latencies)
	events.ProcessP50US = Percentile(latencies, 50).Microseconds()
	events.ProcessP95US = Percentile(latencies, 95).Microseconds()
	events.ProcessMaxUS = Percentile(latencies, 100).Microseconds()
}

type madeIntegration struct {
	id     int64
	path   string
	secret string
}

func createStripeIntegration(ctx context.Context, admin *Client, workspace int64) (madeIntegration, string) {
	suffix, secret := randomHex(6), "whsec_"+randomHex(24)
	var made struct {
		ID         int64   `json:"id"`
		WebhookURL *string `json:"webhook_url"`
	}
	body := map[string]any{
		"provider": "stripe", "name": "load-events-" + suffix, "display_name": "Load events",
		"max_amount_minor": maxEventsRequest, "currencies": []string{"USD"},
		"secrets": map[string]string{"api_key": testprovider.TestAPIKey, "webhook_secret": secret},
	}
	if reply := admin.Do(ctx, "POST", fmt.Sprintf("/api/workspaces/%d/integrations", workspace), body, &made); !reply.OK() {
		switch reply.Code {
		case failureNameTaken, failureSecretReused:
			return madeIntegration{}, reply.Code
		}
		return madeIntegration{}, failureCreate
	}
	if made.WebhookURL == nil {
		removeIntegration(ctx, admin, workspace, made.ID)
		return madeIntegration{}, failureNoPublicURL
	}
	u, err := url.Parse(*made.WebhookURL)
	if err != nil || u.Path == "" {
		removeIntegration(ctx, admin, workspace, made.ID)
		return madeIntegration{}, failureCreate
	}
	return madeIntegration{id: made.ID, path: u.Path, secret: secret}, ""
}

type backlogRun struct {
	accepted    map[int64]int
	unanswered  map[int64]bool
	ops         []Op
	duplicates  int
	rateLimited int
}

func hookEvent(i int, seed uint64) testprovider.Event {
	object := map[string]any{
		"id": fmt.Sprintf("cs_test_load%d", i), "object": "checkout.session", "mode": "payment", "payment_status": "paid",
		"client_reference_id": fmt.Sprintf("%016x%016x", seed, i), "amount_total": i, "currency": "usd",
	}
	return testprovider.NewEvent("checkout.session.completed", object, time.Now())
}

func sendBacklog(ctx context.Context, admin *Client, made madeIntegration, b WebhookBacklog) backlogRun {
	run := backlogRun{accepted: map[int64]int{}, unanswered: map[int64]bool{}}
	var tick <-chan time.Time
	if b.Interval > 0 {
		ticker := time.NewTicker(b.Interval)
		defer ticker.Stop()
		tick = ticker.C
	}
	pace := func() bool {
		if tick == nil {
			return ctx.Err() == nil
		}
		select {
		case <-tick:
			return true
		case <-ctx.Done():
			return false
		}
	}
	client := &http.Client{Transport: admin.http.Transport, Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	for from := 1; from <= b.Events && ctx.Err() == nil; from += senderChunk {
		sender := testprovider.NewSender(admin.Base+made.path, testprovider.WithHTTPClient(client), testprovider.WithSigningSecret(made.secret))
		amounts := map[string]int64{}
		for i := from; i < min(from+senderChunk, b.Events+1) && ctx.Err() == nil; i++ {
			ev := hookEvent(i, b.Seed)
			amounts[ev.ID] = int64(i)
			posts := 1
			if i%duplicateEvery == 0 {
				posts, run.duplicates = 2, run.duplicates+1
			}
			for range posts {
				deliver(ctx, sender, ev, int64(i), b.RetryWait, pace, &run)
			}
		}
		for _, d := range sender.Deliveries() {
			if d.OK() {
				run.accepted[amounts[d.EventID]]++
			}
		}
	}
	return run
}

func deliver(ctx context.Context, sender *testprovider.Sender, ev testprovider.Event, amount int64, retryWait time.Duration, pace func() bool, run *backlogRun) {
	for range maxRateRetries {
		if !pace() {
			return
		}
		start := time.Now()
		d, err := sender.Send(ctx, ev)
		if d.Status == 0 {
			run.unanswered[amount] = true
		}
		if ctx.Err() != nil {
			return
		}
		op := Op{Kind: "webhook_post", Elapsed: time.Since(start), Status: d.Status}
		switch {
		case d.Status == 0:
			op.Code = networkCode(err)
		case d.Status >= 400:
			op.Code = replyCode(d.Response, d.Status)
		}
		run.ops = append(run.ops, op)
		switch d.Status {
		case 0:
			if !sleep(ctx, retryWait) {
				return
			}
		case http.StatusTooManyRequests:
			run.rateLimited++
			if !sleep(ctx, retryAfter(d.Header)) {
				return
			}
		default:
			return
		}
	}
}

func replyCode(raw []byte, status int) string {
	var body struct {
		Code string `json:"code"`
	}
	if json.Unmarshal(raw, &body) != nil || body.Code == "" {
		return fmt.Sprintf("http_%d", status)
	}
	return CleanCode(body.Code)
}

func retryAfter(h http.Header) time.Duration {
	seconds, err := strconv.Atoi(h.Get("Retry-After"))
	if err != nil || seconds < 0 {
		return time.Second
	}
	return time.Duration(min(seconds, 120)) * time.Second
}

func sleep(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx.Err() == nil
	}
	select {
	case <-time.After(d):
		return true
	case <-ctx.Done():
		return false
	}
}

func awaitDrain(ctx context.Context, admin *Client, eventsPath string, every, limit time.Duration) bool {
	deadline := time.Now().Add(limit)
	for {
		outstanding, err := hasOutstanding(ctx, admin, eventsPath)
		if err == nil && !outstanding {
			return true
		}
		if time.Now().After(deadline) || !sleep(ctx, every) {
			return false
		}
	}
}

func hasOutstanding(ctx context.Context, admin *Client, eventsPath string) (bool, error) {
	for _, state := range []string{"pending", "running"} {
		var list hookEventList
		if reply := admin.Do(ctx, "GET", eventsPath+"?limit=1&state="+state, nil, &list); !reply.OK() {
			return false, errors.New("the events list is not readable")
		}
		if len(list.Events) > 0 {
			return true, nil
		}
	}
	return false, nil
}

func listEvents(ctx context.Context, admin *Client, eventsPath string) ([]hookEventView, error) {
	var all []hookEventView
	before := int64(0)
	for {
		path := fmt.Sprintf("%s?limit=%d", eventsPath, eventsPage)
		if before > 0 {
			path += "&before=" + strconv.FormatInt(before, 10)
		}
		var page hookEventList
		if reply := admin.Do(ctx, "GET", path, nil, &page); !reply.OK() {
			return nil, reply.Err("events")
		}
		all = append(all, page.Events...)
		if page.NextBefore == 0 {
			return all, nil
		}
		before = page.NextBefore
	}
}
