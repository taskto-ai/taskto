package loadtest

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/integrations"
)

const (
	inboxHookPath = "/hooks/fedcba9876543210fedcba9876543210"
	inboxRoot     = "/api/workspaces/1"
)

type fakeInbox struct {
	mu            sync.Mutex
	noPublicURL   bool
	createCode    string
	failStep      string
	noGraph       bool
	limitFirst    int
	retryAfter    string
	loseFirst     int
	loseReplies   bool
	dropIndex     int64
	repeatIndex   int64
	pendingPolls  int
	noQueues      bool
	noLoad        bool
	inUse         bool
	posts         int
	badSignatures int
	secret        string
	phone         string
	names         []string
	senders       []string
	seen          map[string]bool
	removed       int
	disabled      int
	reads         int64
	loadFailFirst int
	loadCalls     int
	countReads    int
	totalOff      int
	notIndexed    int
	searches      int
}

func (f *fakeInbox) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	path := strings.TrimPrefix(r.URL.Path, inboxRoot)
	if f.failStep != "" && strings.HasSuffix(path, f.failStep) {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	switch {
	case r.Method == "GET" && path == "/integration-providers":
		options := `["v27.0"]`
		if f.noGraph {
			options = `[]`
		}
		_, _ = io.WriteString(w, `{"providers":[{"id":"stripe","settings":[]},{"id":"meta","settings":[{"name":"graph_version","options":`+options+`}]}]}`)
	case r.Method == "POST" && path == "/integrations":
		f.create(w, r)
	case r.Method == "POST" && path == "/spaces":
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"id":4}`)
	case r.Method == "POST" && path == "/spaces/4/apps":
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"id":9,"version":2}`)
	case r.Method == "GET" && path == "/spaces/4/apps/9/integrations":
		_, _ = io.WriteString(w, `{"slots":[{"slot":"inbox","contract_hash":"abc"}]}`)
	case r.Method == "POST" && path == "/spaces/4/apps/9/integrations/inbox/request":
		_, _ = io.WriteString(w, `{"id":3}`)
	case r.Method == "POST" && path == "/integration-approvals/3/approve":
		_, _ = io.WriteString(w, `{}`)
	case r.Method == "POST" && path == "/spaces/4/apps/9/publish":
		_, _ = io.WriteString(w, `{}`)
	case r.Method == "POST" && r.URL.Path == inboxHookPath:
		f.hook(w, r)
	case r.Method == "GET" && path == "/spaces/4/apps/9/records/query":
		f.list(w, r)
	case r.Method == "GET" && path == "/spaces/4/search/records":
		f.searches++
		incomplete := f.notIndexed > 0
		if incomplete {
			f.notIndexed--
		}
		_, _ = fmt.Fprintf(w, `{"results":[],"incomplete":%t}`, incomplete)
	case r.Method == "GET" && path == "/capacity/load":
		f.load(w)
	case r.Method == "DELETE" && path == "/integrations/7":
		if f.inUse {
			w.WriteHeader(http.StatusConflict)
			_, _ = io.WriteString(w, `{"code":"integration_in_use"}`)
			return
		}
		f.removed++
		w.WriteHeader(http.StatusNoContent)
	case r.Method == "PATCH" && path == "/integrations/7":
		f.disabled++
		_, _ = io.WriteString(w, `{}`)
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeInbox) create(w http.ResponseWriter, r *http.Request) {
	var made struct {
		Name     string            `json:"name"`
		Settings map[string]string `json:"settings"`
		Secrets  map[string]string `json:"secrets"`
	}
	_ = json.NewDecoder(r.Body).Decode(&made)
	f.names = append(f.names, made.Name)
	f.secret, f.phone = made.Secrets["webhook_secret"], made.Settings["whatsapp_phone_number_id"]
	switch {
	case f.createCode != "":
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, `{"code":"`+f.createCode+`"}`)
	case f.noPublicURL:
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"id":7,"webhook_url":null}`)
	default:
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"id":7,"webhook_url":"http://127.0.0.1`+inboxHookPath+`"}`)
	}
}

func (f *fakeInbox) hook(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.posts++
	if f.posts <= f.limitFirst {
		retryAfter := "0"
		if f.retryAfter != "" {
			retryAfter = f.retryAfter
		}
		w.Header().Set("Retry-After", retryAfter)
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"code":"webhook_rate_limited"}`)
		return
	}
	if r.Header.Get(messageSignatureHead) != metaSignature(f.secret, body) {
		f.badSignatures++
		w.WriteHeader(http.StatusNotFound)
		return
	}
	var in struct {
		Entry []struct {
			Changes []struct {
				Value struct {
					Metadata struct {
						Phone string `json:"phone_number_id"`
					} `json:"metadata"`
					Messages []struct {
						ID   string `json:"id"`
						From string `json:"from"`
					} `json:"messages"`
				} `json:"value"`
			} `json:"changes"`
		} `json:"entry"`
	}
	if json.Unmarshal(body, &in) != nil || len(in.Entry) != 1 || in.Entry[0].Changes[0].Value.Metadata.Phone != f.phone {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if f.seen == nil {
		f.seen = map[string]bool{}
	}
	for _, m := range in.Entry[0].Changes[0].Value.Messages {
		index, _ := strconv.ParseInt(strings.TrimPrefix(m.From, "1"), 10, 64)
		if f.seen[m.ID] || index == f.dropIndex {
			continue
		}
		f.seen[m.ID] = true
		f.senders = append(f.senders, "+"+m.From)
		if index == f.repeatIndex {
			f.senders = append(f.senders, "+"+m.From)
		}
	}
	if f.loseReplies || f.posts <= f.loseFirst {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			_ = conn.Close()
		}
		return
	}
	w.WriteHeader(http.StatusOK)
}

func (f *fakeInbox) list(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	offset, _ := strconv.Atoi(r.URL.Query().Get("cursor"))
	end := min(offset+limit, len(f.senders))
	page := struct {
		Records    []map[string]any `json:"records"`
		NextCursor *string          `json:"next_cursor"`
		Total      int              `json:"total"`
	}{Records: []map[string]any{}, Total: len(f.senders) + f.totalOff}
	if limit == 1 {
		f.countReads++
	}
	for _, sender := range f.senders[min(offset, end):end] {
		page.Records = append(page.Records, map[string]any{"data": map[string]string{"sender": sender, "body": "x"}})
	}
	if end < len(f.senders) {
		next := strconv.Itoa(end)
		page.NextCursor = &next
	}
	_ = json.NewEncoder(w).Encode(page)
}

func (f *fakeInbox) load(w http.ResponseWriter) {
	if f.noLoad {
		http.NotFound(w, nil)
		return
	}
	f.loadCalls++
	if f.loadCalls <= f.loadFailFirst {
		w.WriteHeader(http.StatusInternalServerError)
		return
	}
	f.reads += 2
	queues := "null"
	if !f.noQueues {
		pending, running, overdue, lag := 0, 0, 0, 0
		if f.pendingPolls > 0 {
			f.pendingPolls--
			pending, running, overdue, lag = 5, 1, 3, 4
		}
		queues = fmt.Sprintf(`{"integration_messages":{"pending":%d,"running":%d,"overdue":%d,"oldest_due_seconds":%d,"truncated":false}}`, pending, running, overdue, lag)
	}
	_, _ = fmt.Fprintf(w, `{"sqlite":{"busy_returns":%d},"gauges":{"queues":%s}}`, f.reads, queues)
}

func inboxAgainst(t *testing.T, f *fakeInbox, b MessageBacklog) ScenarioResult {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	admin, err := NewClient(srv.URL, false)
	if err != nil {
		t.Fatal(err)
	}
	b.PollEvery = 5 * time.Millisecond
	b.RetryWait = time.Millisecond
	return RunMessageBacklog(context.Background(), admin, 1, b)
}

func TestMessagesAreStoredExactlyOnceDespiteAReplayedDelivery(t *testing.T) {
	f := &fakeInbox{pendingPolls: 3}
	result := inboxAgainst(t, f, MessageBacklog{Messages: 1000, Seed: 5})
	m := result.Messages
	if err := m.Err(); err != nil {
		t.Fatalf("%v: %+v", err, m)
	}
	if m.Requested != 1000 || m.Deliveries != 20 || m.Accepted != 1000 || m.Records != 1000 || m.DuplicateDeliveries != 1 {
		t.Fatalf("%+v", m)
	}
	if f.posts != 21 || f.badSignatures != 0 || len(f.senders) != 1000 {
		t.Fatalf("posts %d, bad signatures %d, records %d", f.posts, f.badSignatures, len(f.senders))
	}
	if m.NotAccepted != 0 || m.Unanswered != 0 || m.Missing != 0 || m.Repeated != 0 || m.Unknown != 0 || m.Undrained != 0 || !m.ExactlyOnce {
		t.Fatalf("%+v", m)
	}
	if level := result.Levels[0].Ops["message_post"]; level.Count != 21 || level.Errors != 0 {
		t.Fatalf("posts: %+v", level)
	}
}

func TestMessagesReportTheQueueGaugesAndTheBusyReturns(t *testing.T) {
	m := inboxAgainst(t, &fakeInbox{pendingPolls: 40}, MessageBacklog{Messages: 100}).Messages
	if err := m.Err(); err != nil {
		t.Fatalf("%v: %+v", err, m)
	}
	if m.QueuePeakPending != 5 || m.QueuePeakRunning != 1 || m.QueuePeakOverdue != 3 || m.LeaseLagMaxSeconds != 4 || m.GaugeSamples < 3 {
		t.Fatalf("%+v", m)
	}
	if m.BusyReturns == nil || *m.BusyReturns <= 0 {
		t.Fatalf("busy returns %v", m.BusyReturns)
	}
	if strings.Join(m.NotMeasured, ",") != notMeasuredRetries {
		t.Fatalf("not measured: %v", m.NotMeasured)
	}
}

func TestMessagesWithoutTheLoadRouteAreCountedByTheirRecordsAndSayWhatIsNotMeasured(t *testing.T) {
	m := inboxAgainst(t, &fakeInbox{noQueues: true}, MessageBacklog{Messages: 60}).Messages
	if err := m.Err(); err != nil {
		t.Fatalf("%v: %+v", err, m)
	}
	if !slices.Contains(m.NotMeasured, notMeasuredLeaseLag) || m.LeaseLagMaxSeconds != 0 || m.GaugeSamples != 0 || m.BusyReturns == nil {
		t.Fatalf("%+v", m)
	}
}

func TestMessagesWithoutTheLoadRouteNeverCountAsDrained(t *testing.T) {
	m := inboxAgainst(t, &fakeInbox{noLoad: true}, MessageBacklog{Messages: 60, DrainTimeout: 60 * time.Millisecond}).Messages
	if m.Failure != failureDrainTimedOut || m.ExactlyOnce || m.Err() == nil {
		t.Fatalf("%+v", m)
	}
	if m.BusyReturns != nil || !slices.Contains(m.NotMeasured, notMeasuredBusyErrors) || !slices.Contains(m.NotMeasured, notMeasuredLeaseLag) {
		t.Fatalf("%+v", m)
	}
}

func TestMessagesRetryAFailedGaugeSampleInsteadOfCountingRecords(t *testing.T) {
	f := &fakeInbox{loadFailFirst: 4}
	m := inboxAgainst(t, f, MessageBacklog{Messages: 60}).Messages
	if err := m.Err(); err != nil {
		t.Fatalf("%v: %+v", err, m)
	}
	if f.countReads != 0 || f.loadCalls <= f.loadFailFirst {
		t.Fatalf("count reads %d, load calls %d", f.countReads, f.loadCalls)
	}
}

func TestMessagesFailWhenTheRecordsTotalIsNotWhatWasRead(t *testing.T) {
	m := inboxAgainst(t, &fakeInbox{totalOff: 2}, MessageBacklog{Messages: 60}).Messages
	if m.Failure != failureTotalMismatch || m.ExactlyOnce || m.Err() == nil {
		t.Fatalf("%+v", m)
	}
}

func TestMessagesFailWhenTheRecordsCannotBeListed(t *testing.T) {
	m := inboxAgainst(t, &fakeInbox{failStep: "/records/query"}, MessageBacklog{Messages: 60}).Messages
	if m.Failure != failureRecordsList || m.ExactlyOnce || m.Err() == nil {
		t.Fatalf("%+v", m)
	}
}

func TestMessagesWaitForTheirRecordsToBeIndexedBeforeEnding(t *testing.T) {
	f := &fakeInbox{notIndexed: 3}
	m := inboxAgainst(t, f, MessageBacklog{Messages: 60}).Messages
	if err := m.Err(); err != nil {
		t.Fatalf("%v: %+v", err, m)
	}
	if f.searches != 4 || f.notIndexed != 0 {
		t.Fatalf("searches %d, left %d", f.searches, f.notIndexed)
	}
	stuck := inboxAgainst(t, &fakeInbox{notIndexed: 1 << 20}, MessageBacklog{Messages: 60, DrainTimeout: 60 * time.Millisecond}).Messages
	if stuck.Failure != failureNotIndexed || stuck.ExactlyOnce || stuck.Err() == nil {
		t.Fatalf("%+v", stuck)
	}
}

func TestMessagesWaitOutALimitAndSendTheSameDeliveryAgain(t *testing.T) {
	f := &fakeInbox{limitFirst: 3}
	m := inboxAgainst(t, f, MessageBacklog{Messages: 120}).Messages
	if err := m.Err(); err != nil {
		t.Fatalf("%v: %+v", err, m)
	}
	if m.RateLimited != 3 || m.Accepted != 120 || m.Records != 120 {
		t.Fatalf("%+v", m)
	}
}

func TestMessagesFailOnALostMessageAndOnARepeatedOne(t *testing.T) {
	lost := inboxAgainst(t, &fakeInbox{dropIndex: 7}, MessageBacklog{Messages: 60}).Messages
	if lost.ExactlyOnce || lost.Missing != 1 || lost.Err() == nil {
		t.Fatalf("a lost message: %+v", lost)
	}
	repeated := inboxAgainst(t, &fakeInbox{repeatIndex: 9}, MessageBacklog{Messages: 60}).Messages
	if repeated.ExactlyOnce || repeated.Repeated != 1 || repeated.Err() == nil {
		t.Fatalf("a repeated message: %+v", repeated)
	}
}

func TestMessagesFailWhenTheQueueNeverDrains(t *testing.T) {
	stuck := inboxAgainst(t, &fakeInbox{pendingPolls: 1 << 20}, MessageBacklog{Messages: 10, DrainTimeout: 60 * time.Millisecond}).Messages
	if stuck.Undrained == 0 || stuck.Failure != failureDrainTimedOut || stuck.ExactlyOnce || stuck.Err() == nil {
		t.Fatalf("%+v", stuck)
	}
	short := inboxAgainst(t, &fakeInbox{noQueues: true, dropIndex: 3}, MessageBacklog{Messages: 10, DrainTimeout: 60 * time.Millisecond}).Messages
	if short.Failure != failureDrainTimedOut || short.Err() == nil {
		t.Fatalf("%+v", short)
	}
}

func TestMessagesSendADeliveryAgainWhenItsReplyIsLost(t *testing.T) {
	m := inboxAgainst(t, &fakeInbox{loseFirst: 3}, MessageBacklog{Messages: 100}).Messages
	if err := m.Err(); err != nil {
		t.Fatalf("%v: %+v", err, m)
	}
	if m.Accepted != 100 || m.Records != 100 || m.Unknown != 0 || m.Unanswered != 0 || m.Repeated != 0 {
		t.Fatalf("%+v", m)
	}
}

func TestMessagesStoredWhoseReplyWasNeverSeenAreNotViolations(t *testing.T) {
	m := inboxAgainst(t, &fakeInbox{loseReplies: true}, MessageBacklog{Messages: 40}).Messages
	if m.Records != 40 || m.Unknown != 0 || m.Unanswered != 40 || m.NotAccepted != 40 || m.Failure != failureMessagesLost || m.Err() == nil {
		t.Fatalf("%+v", m)
	}
}

func TestMessagesStopSendingAtTheirDeadline(t *testing.T) {
	f := &fakeInbox{limitFirst: 1 << 20, retryAfter: "100"}
	started := time.Now()
	m := inboxAgainst(t, f, MessageBacklog{Messages: 100, SendTimeout: 150 * time.Millisecond}).Messages
	if elapsed := time.Since(started); elapsed > 5*time.Second {
		t.Fatalf("took %v", elapsed)
	}
	if m.Failure != failureSendTimedOut || m.ExactlyOnce || m.NotAccepted != 100 || m.Err() == nil {
		t.Fatalf("%+v", m)
	}
	if !m.IntegrationRemoved || f.removed != 1 {
		t.Fatalf("the integration was kept: %+v", m)
	}
}

func TestMessagesDisableAnIntegrationAnApprovalKeepsInUse(t *testing.T) {
	f := &fakeInbox{inUse: true}
	m := inboxAgainst(t, f, MessageBacklog{Messages: 20}).Messages
	if err := m.Err(); err != nil {
		t.Fatalf("%v: %+v", err, m)
	}
	if m.IntegrationRemoved || !m.IntegrationDisabled || f.disabled != 1 {
		t.Fatalf("%+v", m)
	}
}

func TestMessagesSetupFailuresAreClosedCodesAndSendNothing(t *testing.T) {
	cases := map[string]struct {
		f    *fakeInbox
		code string
		made bool
	}{
		"no public url":      {&fakeInbox{noPublicURL: true}, failureNoPublicURL, true},
		"name taken":         {&fakeInbox{createCode: failureNameTaken}, failureNameTaken, false},
		"secret reused":      {&fakeInbox{createCode: failureSecretReused}, failureSecretReused, false},
		"no graph version":   {&fakeInbox{noGraph: true}, failureMessagesSetup, false},
		"space refused":      {&fakeInbox{failStep: "/spaces"}, failureMessagesSetup, true},
		"app refused":        {&fakeInbox{failStep: "/spaces/4/apps"}, failureMessagesSetup, true},
		"approval refused":   {&fakeInbox{failStep: "/approve"}, failureMessagesSetup, true},
		"publish refused":    {&fakeInbox{failStep: "/publish"}, failureMessagesSetup, true},
		"integration failed": {&fakeInbox{failStep: "/integrations"}, failureCreate, false},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			m := inboxAgainst(t, c.f, MessageBacklog{Messages: 10}).Messages
			if m.Failure != c.code || c.f.posts != 0 || m.Err() == nil {
				t.Fatalf("%+v, %d posts", m, c.f.posts)
			}
			if c.made && (!m.IntegrationRemoved || c.f.removed != 1) {
				t.Fatalf("the integration was kept: %+v", m)
			}
		})
	}
}

func TestMessagesNameEachRunsIntegrationSecretAndNumberApart(t *testing.T) {
	f := &fakeInbox{}
	inboxAgainst(t, f, MessageBacklog{Messages: 1})
	name, secret, phone := f.names[0], f.secret, f.phone
	inboxAgainst(t, f, MessageBacklog{Messages: 1})
	if len(f.names) != 2 || f.names[1] == name || f.secret == secret || f.phone == phone || !strings.HasPrefix(name, "load-messages-") {
		t.Fatalf("names %v", f.names)
	}
	if len(phone) != 12 || len(secret) != 32 {
		t.Fatalf("phone %q secret %q", phone, secret)
	}
}

func TestMessagesArePacedUnderTheRoutesLimit(t *testing.T) {
	started := time.Now()
	inboxAgainst(t, &fakeInbox{}, MessageBacklog{Messages: 6 * messageBatch, Interval: 20 * time.Millisecond})
	if elapsed := time.Since(started); elapsed < 100*time.Millisecond {
		t.Fatalf("6 posts at 20ms took %v", elapsed)
	}
	if got := (MessageBacklog{Messages: 10000}).sendLimit(); got < 2*200*defaultHookInterval {
		t.Fatalf("%v is under twice the paced time", got)
	}
	if got := (MessageBacklog{Messages: 1, SendTimeout: time.Second}).sendLimit(); got != time.Second {
		t.Fatalf("%v", got)
	}
}

func TestTheDeliveryIsAWhatsAppBodyTheRealProviderVerifiesAndReads(t *testing.T) {
	provider := integrations.Lookup("meta")
	secret, phone := randomHex(16), randomDigits(12)
	now := time.Now()
	body := whatsAppBody(phone, 9, 1, 1+messageBatch, now)
	header := http.Header{}
	header.Set(messageSignatureHead, metaSignature(secret, body))
	verifier, ok := provider.(integrations.Verifier)
	if !ok {
		t.Fatal("the meta provider verifies no webhook")
	}
	if err := verifier.VerifyWebhook(header, body, integrations.WebhookSecrets{Current: integrations.Secret(secret)}, now); err != nil {
		t.Fatalf("the signature was refused: %v", err)
	}
	header.Set(messageSignatureHead, metaSignature(randomHex(16), body))
	if verifier.VerifyWebhook(header, body, integrations.WebhookSecrets{Current: integrations.Secret(secret)}, now) == nil {
		t.Fatal("a signature of another secret was accepted")
	}
	settings := map[string]string{"whatsapp_phone_number_id": phone}
	receiver := provider.(interface {
		WithSettings(map[string]string, time.Time) integrations.MessageReceiver
	}).WithSettings(settings, now)
	msgs, ok := receiver.NormalizeMessages(body)
	if !ok || len(msgs) != messageBatch {
		t.Fatalf("%d messages, ok %v", len(msgs), ok)
	}
	ids := map[string]bool{}
	for i, msg := range msgs {
		if err := msg.Check(); err != nil {
			t.Fatalf("message %d: %v", i, err)
		}
		if n, ok := messageIndex(msg.FromAddress); !ok || n != int64(i+1) {
			t.Fatalf("message %d came back as %q", i, msg.FromAddress)
		}
		ids[msg.ProviderID] = true
	}
	if len(ids) != messageBatch {
		t.Fatalf("%d distinct provider ids", len(ids))
	}
}

func TestMessageDefinitionDeclaresAMessagesSlotTheServerChecks(t *testing.T) {
	raw, err := json.Marshal(messageDefinition())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"kind":"messages"`, `"message.received"`, `"from":"from_address"`, `"name":"sender"`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("the definition lacks %s: %s", want, raw)
		}
	}
}

func TestMessageResultsHoldNoFreeText(t *testing.T) {
	f := &fakeInbox{}
	m := inboxAgainst(t, f, MessageBacklog{Messages: 5}).Messages
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	for _, free := range []string{"wamid", "load message", "127.0.0.1", "hooks/", "+1", f.secret, f.phone, "Load inbox"} {
		if strings.Contains(string(raw), free) {
			t.Fatalf("%q reached the results: %s", free, raw)
		}
	}
}

func TestMessageIndexRoundTripsAndRefusesOtherAddresses(t *testing.T) {
	for _, n := range []int64{1, 9999, 99999999999} {
		if got, ok := messageIndex(messageAddress(n)); !ok || got != n {
			t.Errorf("%d came back as %d, %v", n, got, ok)
		}
	}
	for _, bad := range []string{"", "+1", "+10", "+10000000000a", "+20000000000001", "+100000000000"} {
		if _, ok := messageIndex(bad); ok {
			t.Errorf("%q was taken for an index", bad)
		}
	}
}

func TestConfigRefusesAMessageBacklogOutOfRangeAndForTheCLICaps(t *testing.T) {
	for _, n := range []int{-1, maxEventsRequest + 1} {
		if err := (Config{InboundMessages: n}).Validate(); err == nil {
			t.Errorf("%d messages were accepted", n)
		}
	}
	if err := (Config{InboundMessages: 10000}).Validate(); err != nil {
		t.Fatal(err)
	}
	if err := (Config{InboundMessages: 1, Scenario: ScenarioCLICaps, DisposableHost: true}).Validate(); err == nil {
		t.Error("the CLI caps scenario took a message backlog")
	}
}

func TestTheMessageBacklogGivesTheServerALoopbackPublicURLUnlessTheOperatorSetOne(t *testing.T) {
	got := (Config{InboundMessages: 1, ServerFlags: []string{"-agent"}}).serverFlags()
	if len(got) != 2 || got[0] != loopbackPublicURL {
		t.Fatalf("flags: %v", got)
	}
	own := (Config{InboundMessages: 1, ServerFlags: []string{"-public-url=http://localhost"}}).serverFlags()
	if len(own) != 1 {
		t.Fatalf("flags: %v", own)
	}
	if none := (Config{ServerFlags: []string{"-agent"}}).serverFlags(); len(none) != 1 {
		t.Fatalf("flags without a backlog: %v", none)
	}
}
