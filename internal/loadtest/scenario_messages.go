package loadtest

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	messageBatch          = 50
	messageDuplicateEvery = 20
	messagesPage          = 200
	messageAddressPrefix  = "+1"
	messageSenderField    = "sender"
	messageSignatureHead  = "X-Hub-Signature-256"
	messageReplyLimit     = 64 << 10
)

const (
	failureMessagesSetup = "messages_setup_failed"
	failureRecordsList   = "records_list_failed"
	failureMessagesLost  = "messages_not_accepted"
	failureTotalMismatch = "records_total_mismatch"
	failureNotIndexed    = "records_index_timed_out"
	notMeasuredRetries   = "retries"
)

type MessageBacklog struct {
	Messages     int
	Interval     time.Duration
	PollEvery    time.Duration
	DrainTimeout time.Duration
	SendTimeout  time.Duration
	RetryWait    time.Duration
	Seed         uint64
}

func (b MessageBacklog) deliveries() int {
	return (b.Messages + messageBatch - 1) / messageBatch
}

func (b MessageBacklog) sendLimit() time.Duration {
	if b.SendTimeout > 0 {
		return b.SendTimeout
	}
	return 2*time.Duration(b.deliveries())*max(b.Interval, defaultHookInterval) + sendSlack
}

type MessagesResult struct {
	Requested           int      `json:"requested"`
	BatchSize           int      `json:"batch_size"`
	Deliveries          int      `json:"deliveries"`
	Accepted            int      `json:"accepted"`
	NotAccepted         int      `json:"not_accepted"`
	Unanswered          int      `json:"unanswered"`
	DuplicateDeliveries int      `json:"duplicate_deliveries"`
	RateLimited         int      `json:"rate_limited"`
	Records             int      `json:"records"`
	Missing             int      `json:"missing"`
	Repeated            int      `json:"repeated"`
	Unknown             int      `json:"unknown"`
	Undrained           int64    `json:"undrained"`
	ExactlyOnce         bool     `json:"exactly_once"`
	SendMS              int64    `json:"send_ms"`
	DrainMS             int64    `json:"drain_ms"`
	DrainAfterSendMS    int64    `json:"drain_after_send_ms"`
	IndexAfterDrainMS   int64    `json:"index_after_drain_ms"`
	GaugeSamples        int      `json:"gauge_samples"`
	QueuePeakPending    int64    `json:"queue_peak_pending"`
	QueuePeakRunning    int64    `json:"queue_peak_running"`
	QueuePeakOverdue    int64    `json:"queue_peak_overdue"`
	LeaseLagMaxSeconds  int64    `json:"lease_lag_max_seconds"`
	QueueTruncated      bool     `json:"queue_truncated"`
	BusyReturns         *int64   `json:"busy_returns"`
	NotMeasured         []string `json:"not_measured"`
	IntegrationRemoved  bool     `json:"integration_removed"`
	IntegrationDisabled bool     `json:"integration_disabled"`
	Failure             string   `json:"failure,omitempty"`
	PostsPerMinuteCap   int      `json:"posts_per_minute_cap"`
}

func (m *MessagesResult) Err() error {
	switch {
	case m == nil:
		return nil
	case m.Failure != "":
		return fmt.Errorf("the inbound message backlog scenario did not run to its end: %s", m.Failure)
	case !m.ExactlyOnce:
		return fmt.Errorf("the inbound messages were not applied exactly once: %d not accepted, %d missing, %d repeated, %d unknown, %d undrained", m.NotAccepted, m.Missing, m.Repeated, m.Unknown, m.Undrained)
	}
	return nil
}

func (m *MessagesResult) fail(code string) {
	if m.Failure == "" {
		m.Failure = code
	}
}

type messageTarget struct {
	integration int64
	hookPath    string
	secret      string
	phone       string
	records     string
	search      string
}

type loadSample struct {
	read      bool
	queues    bool
	pending   int64
	running   int64
	overdue   int64
	lag       int64
	truncated bool
	busy      int64
}

func readLoadSample(ctx context.Context, admin *Client, workspace int64) loadSample {
	var body struct {
		SQLite struct {
			BusyReturns int64 `json:"busy_returns"`
		} `json:"sqlite"`
		Gauges struct {
			Queues *struct {
				Messages struct {
					Pending          int64 `json:"pending"`
					Running          int64 `json:"running"`
					Overdue          int64 `json:"overdue"`
					OldestDueSeconds int64 `json:"oldest_due_seconds"`
					Truncated        bool  `json:"truncated"`
				} `json:"integration_messages"`
			} `json:"queues"`
		} `json:"gauges"`
	}
	if !admin.Do(ctx, "GET", fmt.Sprintf("/api/workspaces/%d/capacity/load", workspace), nil, &body).OK() {
		return loadSample{}
	}
	s := loadSample{read: true, busy: body.SQLite.BusyReturns}
	if q := body.Gauges.Queues; q != nil {
		m := q.Messages
		s.queues, s.pending, s.running, s.overdue, s.lag, s.truncated = true, m.Pending, m.Running, m.Overdue, m.OldestDueSeconds, m.Truncated
	}
	return s
}

type gaugeLog struct {
	mu        sync.Mutex
	samples   int
	queues    bool
	read      bool
	peak      loadSample
	firstBusy *int64
	lastBusy  *int64
	last      loadSample
}

func (g *gaugeLog) observe(s loadSample) {
	if !s.read {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	g.read, g.last = true, s
	if g.firstBusy == nil {
		g.firstBusy = &s.busy
	}
	g.lastBusy = &s.busy
	if !s.queues {
		return
	}
	g.samples++
	g.queues = true
	g.peak.pending, g.peak.running = max(g.peak.pending, s.pending), max(g.peak.running, s.running)
	g.peak.overdue, g.peak.lag = max(g.peak.overdue, s.overdue), max(g.peak.lag, s.lag)
	g.peak.truncated = g.peak.truncated || s.truncated
}

func (g *gaugeLog) watch(ctx context.Context, admin *Client, workspace int64, every time.Duration) (stop func()) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			g.observe(readLoadSample(ctx, admin, workspace))
			if !sleep(ctx, every) {
				return
			}
		}
	}()
	return func() { cancel(); <-done }
}

func (g *gaugeLog) summarize(m *MessagesResult) {
	g.mu.Lock()
	defer g.mu.Unlock()
	m.GaugeSamples = g.samples
	if g.queues {
		m.QueuePeakPending, m.QueuePeakRunning, m.QueuePeakOverdue = g.peak.pending, g.peak.running, g.peak.overdue
		m.LeaseLagMaxSeconds, m.QueueTruncated = g.peak.lag, g.peak.truncated
		m.Undrained = g.last.pending + g.last.running
	} else {
		m.NotMeasured = append(m.NotMeasured, notMeasuredLeaseLag)
	}
	if g.firstBusy != nil && g.lastBusy != nil {
		delta := max(*g.lastBusy-*g.firstBusy, 0)
		m.BusyReturns = &delta
	} else {
		m.NotMeasured = append(m.NotMeasured, notMeasuredBusyErrors)
	}
}

func randomDigits(n int) string {
	var raw [8]byte
	_, _ = rand.Read(raw[:])
	return strconv.FormatUint(binary.BigEndian.Uint64(raw[:])%9_000_000_000_000+1_000_000_000_000, 10)[:n]
}

func messageAddress(i int64) string {
	return fmt.Sprintf("%s%011d", messageAddressPrefix, i)
}

func messageIndex(address string) (int64, bool) {
	digits, ok := strings.CutPrefix(address, messageAddressPrefix)
	if !ok || len(digits) != 11 {
		return 0, false
	}
	n, err := strconv.ParseInt(digits, 10, 64)
	return n, err == nil && n > 0
}

func metaSignature(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func whatsAppBody(phone string, seed uint64, from, to int, at time.Time) []byte {
	type text struct {
		Body string `json:"body"`
	}
	type message struct {
		ID        string `json:"id"`
		From      string `json:"from"`
		Timestamp string `json:"timestamp"`
		Type      string `json:"type"`
		Text      text   `json:"text"`
	}
	msgs := make([]message, 0, to-from)
	for i := from; i < to; i++ {
		msgs = append(msgs, message{
			ID: fmt.Sprintf("wamid.load%x.%d", seed, i), From: strings.TrimPrefix(messageAddress(int64(i)), "+"),
			Timestamp: strconv.FormatInt(at.Unix(), 10), Type: "text", Text: text{Body: fmt.Sprintf("load message %d", i)},
		})
	}
	raw, err := json.Marshal(map[string]any{
		"object": "whatsapp_business_account",
		"entry": []any{map[string]any{"changes": []any{map[string]any{
			"field": "messages", "value": map[string]any{"metadata": map[string]string{"phone_number_id": phone}, "messages": msgs},
		}}}},
	})
	if err != nil {
		panic(err)
	}
	return raw
}

func messageDefinition() map[string]any {
	return map[string]any{
		"components": []any{map[string]any{"id": "root", "component": "Text", "text": "Inbox"}},
		"collection": map[string]any{"fields": []any{
			map[string]string{"name": messageSenderField, "type": "string"}, map[string]string{"name": "body", "type": "string"},
		}},
		"actions": map[string]any{"add": map[string]string{"kind": "insert"}},
		"integrations": map[string]any{"inbox": map[string]any{"kind": "messages", "on": map[string]any{
			"message.received": map[string]any{"set": map[string]any{
				messageSenderField: map[string]string{"from": "from_address"}, "body": map[string]string{"from": "body"},
			}},
		}}},
	}
}

func graphVersion(ctx context.Context, admin *Client, workspace int64) string {
	var registry struct {
		Providers []struct {
			ID       string `json:"id"`
			Settings []struct {
				Name    string   `json:"name"`
				Options []string `json:"options"`
			} `json:"settings"`
		} `json:"providers"`
	}
	if !admin.Do(ctx, "GET", fmt.Sprintf("/api/workspaces/%d/integration-providers", workspace), nil, &registry).OK() {
		return ""
	}
	for _, p := range registry.Providers {
		for _, s := range p.Settings {
			if p.ID == "meta" && s.Name == "graph_version" && len(s.Options) > 0 {
				return s.Options[0]
			}
		}
	}
	return ""
}

func setupMessageTarget(ctx context.Context, admin *Client, workspace int64, t *messageTarget) string {
	version := graphVersion(ctx, admin, workspace)
	if version == "" {
		return failureMessagesSetup
	}
	suffix := randomHex(6)
	t.secret, t.phone = randomHex(16), randomDigits(12)
	var made struct {
		ID         int64   `json:"id"`
		WebhookURL *string `json:"webhook_url"`
	}
	body := map[string]any{
		"provider": "meta", "name": "load-messages-" + suffix, "display_name": "Load messages",
		"settings": map[string]string{"whatsapp_phone_number_id": t.phone, "graph_version": version},
		"secrets":  map[string]string{"access_token": strings.Repeat("a", 50), "webhook_secret": t.secret},
	}
	if reply := admin.Do(ctx, "POST", fmt.Sprintf("/api/workspaces/%d/integrations", workspace), body, &made); !reply.OK() {
		switch reply.Code {
		case failureNameTaken, failureSecretReused:
			return reply.Code
		}
		return failureCreate
	}
	t.integration = made.ID
	if made.WebhookURL == nil {
		return failureNoPublicURL
	}
	u, err := url.Parse(*made.WebhookURL)
	if err != nil || u.Path == "" {
		return failureCreate
	}
	t.hookPath = u.Path
	return publishMessageApp(ctx, admin, workspace, t, suffix)
}

func publishMessageApp(ctx context.Context, admin *Client, workspace int64, t *messageTarget, suffix string) string {
	var space struct {
		ID int64 `json:"id"`
	}
	if !admin.Do(ctx, "POST", fmt.Sprintf("/api/workspaces/%d/spaces", workspace), map[string]string{"name": "Load messages " + suffix}, &space).OK() {
		return failureMessagesSetup
	}
	apps := fmt.Sprintf("/api/workspaces/%d/spaces/%d/apps", workspace, space.ID)
	var app struct {
		ID      int64 `json:"id"`
		Version int64 `json:"version"`
	}
	if !admin.Do(ctx, "POST", apps, map[string]any{"name": "Load inbox " + suffix, "definition": messageDefinition()}, &app).OK() {
		return failureMessagesSetup
	}
	path := fmt.Sprintf("%s/%d", apps, app.ID)
	t.records = path + "/records/query"
	t.search = fmt.Sprintf("/api/workspaces/%d/spaces/%d/search/records", workspace, space.ID)
	var status struct {
		Slots []struct {
			ContractHash string `json:"contract_hash"`
		} `json:"slots"`
	}
	if !admin.Do(ctx, "GET", path+"/integrations", nil, &status).OK() || len(status.Slots) != 1 {
		return failureMessagesSetup
	}
	var approval struct {
		ID int64 `json:"id"`
	}
	if !admin.Do(ctx, "POST", path+"/integrations/inbox/request", map[string]any{"contract_hash": status.Slots[0].ContractHash}, &approval).OK() {
		return failureMessagesSetup
	}
	decision := map[string]any{"integration_id": t.integration, "allow_space": true}
	if !admin.Do(ctx, "POST", fmt.Sprintf("/api/workspaces/%d/integration-approvals/%d/approve", workspace, approval.ID), decision, nil).OK() {
		return failureMessagesSetup
	}
	if !admin.Do(ctx, "POST", path+"/publish", map[string]any{"version": app.Version, "acknowledge": []any{}}, nil).OK() {
		return failureMessagesSetup
	}
	return ""
}

func endMessageIntegration(ctx context.Context, admin *Client, workspace, id int64) (removed, disabled bool) {
	if removeIntegration(ctx, admin, workspace, id) {
		return true, false
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupLimit)
	defer cancel()
	return false, admin.Do(ctx, "PATCH", fmt.Sprintf("/api/workspaces/%d/integrations/%d", workspace, id), map[string]bool{"disabled": true}, nil).OK()
}

type messageRun struct {
	accepted    map[int64]int
	unanswered  map[int64]bool
	ops         []Op
	duplicates  int
	rateLimited int
}

func pacer(ctx context.Context, interval time.Duration) (pace func() bool, stop func()) {
	if interval <= 0 {
		return func() bool { return ctx.Err() == nil }, func() {}
	}
	ticker := time.NewTicker(interval)
	return func() bool {
		select {
		case <-ticker.C:
			return true
		case <-ctx.Done():
			return false
		}
	}, ticker.Stop
}

func postMessages(ctx context.Context, client *http.Client, target string, secret string, body []byte) (int, http.Header, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return 0, nil, nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(messageSignatureHead, metaSignature(secret, body))
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, messageReplyLimit))
	if err != nil {
		return 0, nil, nil, err
	}
	return resp.StatusCode, resp.Header, raw, nil
}

func (run *messageRun) deliver(ctx context.Context, client *http.Client, target, secret string, body []byte, from, to int, retryWait time.Duration, pace func() bool) bool {
	for range maxRateRetries {
		if !pace() {
			return false
		}
		start := time.Now()
		status, header, raw, err := postMessages(ctx, client, target, secret, body)
		if status == 0 {
			for i := from; i < to; i++ {
				run.unanswered[int64(i)] = true
			}
		}
		if ctx.Err() != nil {
			return false
		}
		op := Op{Kind: "message_post", Elapsed: time.Since(start), Status: status}
		switch {
		case status == 0:
			op.Code = networkCode(err)
		case status >= 400:
			op.Code = replyCode(raw, status)
		}
		run.ops = append(run.ops, op)
		switch status {
		case 0:
			if !sleep(ctx, retryWait) {
				return false
			}
		case http.StatusTooManyRequests:
			run.rateLimited++
			if !sleep(ctx, retryAfter(header)) {
				return false
			}
		default:
			return status >= 200 && status < 300
		}
	}
	return false
}

func sendMessages(ctx context.Context, admin *Client, t messageTarget, b MessageBacklog) messageRun {
	run := messageRun{accepted: map[int64]int{}, unanswered: map[int64]bool{}}
	pace, stop := pacer(ctx, b.Interval)
	defer stop()
	client := &http.Client{Transport: admin.http.Transport, Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	target := admin.Base + t.hookPath
	at := time.Now()
	for d := 0; d < b.deliveries() && ctx.Err() == nil; d++ {
		from := d*messageBatch + 1
		to := min(from+messageBatch, b.Messages+1)
		body := whatsAppBody(t.phone, b.Seed, from, to, at)
		posts := 1
		if (d+1)%messageDuplicateEvery == 0 {
			posts, run.duplicates = 2, run.duplicates+1
		}
		for range posts {
			if run.deliver(ctx, client, target, t.secret, body, from, to, b.RetryWait, pace) {
				for i := from; i < to; i++ {
					run.accepted[int64(i)]++
				}
			}
		}
	}
	for i := range run.accepted {
		delete(run.unanswered, i)
	}
	return run
}

func countRecords(ctx context.Context, admin *Client, path string) (int, error) {
	var page struct {
		Total int `json:"total"`
	}
	if reply := admin.Do(ctx, "GET", path+"?limit=1", nil, &page); !reply.OK() {
		return 0, reply.Err("records")
	}
	return page.Total, nil
}

func listMessageRecords(ctx context.Context, admin *Client, path string) (indexes []int64, total int, err error) {
	cursor := ""
	for first := true; ; first = false {
		query := path + "?limit=" + strconv.Itoa(messagesPage)
		if cursor != "" {
			query += "&cursor=" + url.QueryEscape(cursor)
		}
		var page struct {
			Records []struct {
				Data map[string]any `json:"data"`
			} `json:"records"`
			NextCursor *string `json:"next_cursor"`
			Total      int     `json:"total"`
		}
		if reply := admin.Do(ctx, "GET", query, nil, &page); !reply.OK() {
			return nil, 0, reply.Err("records")
		}
		if first {
			total = page.Total
		}
		for _, r := range page.Records {
			sender, _ := r.Data[messageSenderField].(string)
			index, ok := messageIndex(sender)
			if !ok {
				index = -1
			}
			indexes = append(indexes, index)
		}
		if page.NextCursor == nil || *page.NextCursor == "" {
			return indexes, total, nil
		}
		cursor = *page.NextCursor
	}
}

func awaitMessageDrain(ctx context.Context, admin *Client, workspace int64, t messageTarget, expected int, gauges *gaugeLog, every, limit time.Duration) bool {
	deadline := time.Now().Add(limit)
	for {
		sample := readLoadSample(ctx, admin, workspace)
		gauges.observe(sample)
		switch {
		case sample.queues && sample.pending+sample.running == 0:
			return true
		case sample.read && !sample.queues:
			if total, err := countRecords(ctx, admin, t.records); err == nil && total >= expected {
				return true
			}
		}
		if time.Now().After(deadline) || !sleep(ctx, every) {
			return false
		}
	}
}

func awaitRecordsIndexed(ctx context.Context, admin *Client, t messageTarget, every, limit time.Duration) bool {
	deadline := time.Now().Add(limit)
	for {
		var found struct {
			Incomplete bool `json:"incomplete"`
		}
		if admin.Do(ctx, "GET", t.search+"?limit=1&q=load", nil, &found).OK() && !found.Incomplete {
			return true
		}
		if time.Now().After(deadline) || !sleep(ctx, every) {
			return false
		}
	}
}

func RunMessageBacklog(ctx context.Context, admin *Client, workspace int64, b MessageBacklog) ScenarioResult {
	result := ScenarioResult{Name: "inbound_messages", Levels: []LevelResult{}}
	res := &MessagesResult{
		Requested: b.Messages, BatchSize: messageBatch, Deliveries: b.deliveries(), PostsPerMinuteCap: webhookPerMinute,
		NotMeasured: []string{notMeasuredRetries},
	}
	result.Messages = res
	if b.PollEvery <= 0 {
		b.PollEvery = defaultPollEvery
	}
	if b.DrainTimeout <= 0 {
		b.DrainTimeout = defaultDrainLimit
	}
	if b.RetryWait <= 0 {
		b.RetryWait = defaultRetryWait
	}
	var target messageTarget
	defer func() {
		if target.integration != 0 {
			res.IntegrationRemoved, res.IntegrationDisabled = endMessageIntegration(ctx, admin, workspace, target.integration)
		}
	}()
	if failure := setupMessageTarget(ctx, admin, workspace, &target); failure != "" {
		res.Failure = failure
		return result
	}
	gauges := &gaugeLog{}
	gauges.observe(readLoadSample(ctx, admin, workspace))
	stopWatching := gauges.watch(ctx, admin, workspace, b.PollEvery)

	start := time.Now()
	sendCtx, stopSending := context.WithTimeout(ctx, b.sendLimit())
	run := sendMessages(sendCtx, admin, target, b)
	timedOut := sendCtx.Err() != nil && ctx.Err() == nil && len(run.accepted) < b.Messages
	stopSending()
	res.SendMS = time.Since(start).Milliseconds()
	res.Accepted, res.DuplicateDeliveries, res.RateLimited = len(run.accepted), run.duplicates, run.rateLimited
	res.NotAccepted, res.Unanswered = b.Messages-res.Accepted, len(run.unanswered)
	if timedOut {
		res.fail(failureSendTimedOut)
	}
	result.Levels = append(result.Levels, LevelResult{
		Clients: 1, DurationMS: res.SendMS, Ops: map[string]OpStats{"message_post": Summarize(run.ops, time.Since(start))},
	})
	sentAt := time.Now()

	drained := awaitMessageDrain(ctx, admin, workspace, target, res.Accepted, gauges, b.PollEvery, b.DrainTimeout)
	res.DrainMS = time.Since(start).Milliseconds()
	res.DrainAfterSendMS = time.Since(sentAt).Milliseconds()
	stopWatching()
	gauges.observe(readLoadSample(ctx, admin, workspace))
	gauges.summarize(res)

	stored, total, err := listMessageRecords(ctx, admin, target.records)
	if err != nil {
		res.fail(failureRecordsList)
		return result
	}
	res.Records = len(stored)
	res.Missing, res.Repeated, res.Unknown = checkIndexesExactlyOnce(run.accepted, run.unanswered, stored)
	if total != len(stored) {
		res.fail(failureTotalMismatch)
	}
	if !drained {
		res.fail(failureDrainTimedOut)
	} else {
		indexStart := time.Now()
		if !awaitRecordsIndexed(ctx, admin, target, b.PollEvery, b.DrainTimeout) {
			res.fail(failureNotIndexed)
		}
		res.IndexAfterDrainMS = time.Since(indexStart).Milliseconds()
	}
	if res.NotAccepted > 0 {
		res.fail(failureMessagesLost)
	}
	res.ExactlyOnce = res.Failure == "" && res.NotAccepted == 0 && res.Missing == 0 && res.Repeated == 0 && res.Unknown == 0 && res.Undrained == 0
	return result
}
