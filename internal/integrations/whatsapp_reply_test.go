package integrations

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/apps"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/msgsend"
)

const replyApp = `{
  "components": [{"id":"root","component":"Text","text":"Inbox"}],
  "collection": {"fields": [
    {"name": "channel", "type": "choice", "options": ["whatsapp", "instagram"], "required": true},
    {"name": "sender", "type": "string", "max_length": 320, "required": true},
    {"name": "body", "type": "string", "max_length": 4096, "required": true},
    {"name": "answer", "type": "string", "max_length": 200},
    {"name": "sent", "type": "string", "max_length": 40}
  ]},
  "actions": {
    "add": {"kind": "insert"},
    "reply": {"kind": "update", "effects": [{"kind": "send_message", "integration": "inbox", "to_field": "sender", "channel_field": "channel", "text_field": "answer", "sent_at_field": "sent"}]}
  },
  "integrations": {"inbox": {"kind": "messages", "on": {"message.received": {"set": {
    "channel": {"from": "channel"}, "sender": {"from": "from_address"}, "body": {"from": "body"}}}}}}
}`

type graphCall struct {
	path, authorization string
	body                map[string]any
}

type graphFake struct {
	mu    sync.Mutex
	mode  string
	calls []graphCall
	srv   *httptest.Server
}

func newGraphFake(t *testing.T) *graphFake {
	t.Helper()
	g := &graphFake{mode: "ok"}
	g.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		g.mu.Lock()
		g.calls = append(g.calls, graphCall{path: r.URL.Path, authorization: r.Header.Get("Authorization"), body: body})
		mode := g.mode
		g.mu.Unlock()
		switch mode {
		case "drop":
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
		case "closed":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"code":131047}}`))
		case "echo":
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": 1, "message": r.Header.Get("Authorization")}})
		case "echoid":
			bearer := r.Header.Get("Authorization")
			if recipient, ok := body["recipient"].(map[string]any); ok {
				_ = json.NewEncoder(w).Encode(map[string]any{"recipient_id": recipient["id"], "message_id": bearer})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"messages": []map[string]string{{"id": bearer}}})
		case "token":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"code":190}}`))
		case "igclosed":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"code":10,"error_subcode":2534022}}`))
		case "unsupported":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"code":131062}}`))
		default:
			if recipient, ok := body["recipient"].(map[string]any); ok {
				_ = json.NewEncoder(w).Encode(map[string]any{"recipient_id": recipient["id"], "message_id": "mid.reply"})
				return
			}
			_, _ = w.Write([]byte(`{"messaging_product":"whatsapp","contacts":[{"input":"` + providerEchoMarker + `"}],"messages":[{"id":"wamid.reply"}]}`))
		}
	}))
	t.Cleanup(g.srv.Close)
	return g
}

func (g *graphFake) setMode(mode string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.mode = mode
}

func (g *graphFake) requests() []graphCall {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]graphCall(nil), g.calls...)
}

type replyRig struct {
	*env
	graph    *graphFake
	apps     *apps.Service
	owner    *client
	ws       int64
	space    int64
	in       Integration
	app      apps.App
	secret   string
	approval apps.IntegrationApproval
	before   atomic.Pointer[func()]
	appJSON  string

	extraSecrets map[string]string
}

type interposedSender struct {
	*Service
	rig *replyRig
}

func (s interposedSender) SendMessage(ctx context.Context, req msgsend.Request) (msgsend.Sent, error) {
	if before := s.rig.before.Load(); before != nil {
		(*before)()
	}
	return s.Service.SendMessage(ctx, req)
}

func (r *replyRig) beforeSend(fn func()) {
	if fn == nil {
		r.before.Store(nil)
		return
	}
	r.before.Store(&fn)
}

func (r *replyRig) appsPath(rest string) string {
	return fmt.Sprintf("/api/workspaces/%d/spaces/%d/apps%s", r.ws, r.space, rest)
}

func newReplyRig(t *testing.T, settings map[string]string) *replyRig {
	t.Helper()
	return newReplyRigWithSecrets(t, settings, nil)
}

func newReplyRigWithSecrets(t *testing.T, settings map[string]string, extra map[string]string) *replyRig {
	t.Helper()
	g := newGraphFake(t)
	policy := egress.MustParse("127.0.0.1")
	e := newEnvWith(t, Options{PublicURL: hookOrigin, Egress: &policy, ClientOptions: []ClientOption{WithTestEndpoint(strings.TrimPrefix(g.srv.URL, "http://")), WithoutConnectionReuse()}})
	accounts := auth.New(e.db, auth.Options{HashParams: auth.Params{Memory: 64, Time: 1, Threads: 1}, SetupToken: setupToken})
	spaces := access.New(e.db, accounts)
	r := &replyRig{env: e, graph: g, secret: strings.Repeat("0123456789abcdef", 2), extraSecrets: extra}
	r.apps = apps.New(e.db, spaces).WithPlatform(apps.Platform{ProviderKinds: func(p string) []string {
		if p == "meta" {
			return []string{"messages"}
		}
		return nil
	}, Messages: interposedSender{Service: e.svc, rig: r}}).WithOutboxPoll(25 * time.Millisecond)
	mux := http.NewServeMux()
	accounts.Routes(mux)
	spaces.Routes(mux)
	e.svc.Routes(mux, accounts, spaces)
	e.svc.HookRoutes(mux)
	r.apps.Routes(mux)
	r.apps.ApprovalRoutes(mux, accounts)
	e.h = accounts.ClientAddr(auth.CSRF(mux))
	e.svc.UseRecords(r.apps)
	e.svc.UseMessages(r.apps, r.apps)
	r.owner, r.ws = e.setup()
	r.space = e.privateSpace(r.owner, r.ws)
	r.in = r.connect("whatsapp", settings, r.secret)
	r.app, r.approval = r.publish("Inbox")
	stop := r.apps.StartOutbox(context.Background())
	t.Cleanup(stop)
	return r
}

func (r *replyRig) connect(name string, settings map[string]string, secret string) Integration {
	r.t.Helper()
	settings["graph_version"] = MetaGraphVersion
	secrets := map[string]string{"access_token": strings.Repeat("a", 50), "webhook_secret": secret}
	for k, v := range r.extraSecrets {
		secrets[k] = v
	}
	in := r.create(r.owner, r.ws, map[string]any{"provider": "meta", "name": name, "settings": settings, "secrets": secrets})
	if _, err := r.db.Exec(`INSERT INTO integration_spaces (integration_id, space_id) VALUES (?, ?)`, in.ID, r.space); err != nil {
		r.t.Fatal(err)
	}
	return in
}

func (r *replyRig) request(app apps.App, integration int64) apps.IntegrationApproval {
	r.t.Helper()
	path := r.appsPath(fmt.Sprintf("/%d/integrations", app.ID))
	rec := r.owner.do(http.MethodGet, path, nil)
	expect(r.t, rec, http.StatusOK)
	hash := decode[apps.IntegrationStatus](r.t, rec).Slots[0].ContractHash
	rec = r.owner.do(http.MethodPost, path+"/inbox/request", map[string]any{"contract_hash": hash})
	expect(r.t, rec, http.StatusOK)
	approval := decode[apps.IntegrationApproval](r.t, rec)
	expect(r.t, r.owner.do(http.MethodPost, wsPath(r.ws, fmt.Sprintf("integration-approvals/%d/approve", approval.ID)), map[string]any{"integration_id": integration}), http.StatusOK)
	return approval
}

func (r *replyRig) draft(name string) apps.App {
	r.t.Helper()
	var def any
	source := replyApp
	if r.appJSON != "" {
		source = r.appJSON
	}
	if err := json.Unmarshal([]byte(source), &def); err != nil {
		r.t.Fatal(err)
	}
	rec := r.owner.do(http.MethodPost, r.appsPath(""), map[string]any{"name": name, "definition": def})
	expect(r.t, rec, http.StatusCreated)
	return decode[apps.App](r.t, rec)
}

func (r *replyRig) publish(name string) (apps.App, apps.IntegrationApproval) {
	r.t.Helper()
	app := r.draft(name)
	approval := r.request(app, r.in.ID)
	expect(r.t, r.owner.do(http.MethodPost, r.appsPath(fmt.Sprintf("/%d/publish", app.ID)), map[string]any{"version": app.Version, "acknowledge": []any{}}), http.StatusOK)
	return app, approval
}

func (r *replyRig) deliver(body string) {
	r.t.Helper()
	mac := hmac.New(sha256.New, []byte(r.secret))
	_, _ = mac.Write([]byte(body))
	req := httptest.NewRequest(http.MethodPost, strings.TrimPrefix(*r.in.WebhookURL, hookOrigin), strings.NewReader(body))
	req.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	res := httptest.NewRecorder()
	r.h.ServeHTTP(res, req)
	expect(r.t, res, http.StatusOK)
	r.svc.drainMessages(context.Background())
}

func (r *replyRig) whatsApp(id, from, fromUser string) int64 {
	r.t.Helper()
	sender := fmt.Sprintf(`"from":%q`, from)
	if from == "" {
		sender = fmt.Sprintf(`"from_user_id":%q`, fromUser)
	}
	r.deliver(fmt.Sprintf(`{"object":"whatsapp_business_account","entry":[{"changes":[{"field":"messages","value":{"metadata":{"phone_number_id":"12345"},"messages":[{"id":%q,%s,"timestamp":"%d","type":"text","text":{"body":"hello"}}]}}]}]}`, id, sender, time.Now().Unix()))
	return r.latestRecord()
}

func hasRecipient(body map[string]any) bool {
	_, ok := body["recipient"]
	return ok
}

func (r *replyRig) whatsAppWithParent(id, fromUser, parent string) int64 {
	r.t.Helper()
	r.deliver(fmt.Sprintf(`{"object":"whatsapp_business_account","entry":[{"changes":[{"field":"messages","value":{"metadata":{"phone_number_id":"12345"},"messages":[{"id":%q,"from_user_id":%q,"from_parent_user_id":%q,"timestamp":"%d","type":"text","text":{"body":"hello"}}]}}]}]}`, id, fromUser, parent, time.Now().Unix()))
	return r.latestRecord()
}

func (r *replyRig) instagram(id string) int64 {
	r.t.Helper()
	r.deliver(fmt.Sprintf(`{"object":"instagram","entry":[{"id":"67890","messaging":[{"sender":{"id":"55555"},"timestamp":%d,"message":{"mid":%q,"text":"hello"}}]}]}`, time.Now().UnixMilli(), id))
	return r.latestRecord()
}

func (r *replyRig) latestRecord() int64 {
	r.t.Helper()
	var id int64
	if err := r.db.QueryRow(`SELECT coalesce(max(id), 0) FROM records WHERE collection_id = (SELECT id FROM record_collections WHERE app_id = ? AND name = 'records')`, r.app.ID).Scan(&id); err != nil || id == 0 {
		r.t.Fatalf("no record: %v", err)
	}
	return id
}

func (r *replyRig) reply(record int64, text string) *httptest.ResponseRecorder {
	r.t.Helper()
	a := apps.ClientAction{Name: "reply", SurfaceID: apps.SurfaceID(r.app.ID), SourceComponentID: "add", Context: map[string]any{"id": record, "answer": text}}
	return r.owner.do(http.MethodPost, r.appsPath(fmt.Sprintf("/%d/actions", r.app.ID)), a)
}

type replyEntry struct {
	id          int64
	state, code string
}

func (r *replyRig) entry() replyEntry {
	r.t.Helper()
	var e replyEntry
	err := r.db.QueryRow(`SELECT id, state, coalesce(error_code, '') FROM app_effects WHERE app_id = ? ORDER BY id DESC LIMIT 1`, r.app.ID).Scan(&e.id, &e.state, &e.code)
	if err != nil {
		return replyEntry{}
	}
	return e
}

func (r *replyRig) settled(states ...string) replyEntry {
	r.t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		e := r.entry()
		for _, s := range states {
			if e.state == s {
				return e
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	r.t.Fatalf("the entry never reached %v: %+v", states, r.entry())
	return replyEntry{}
}

func (r *replyRig) replay(effect int64) {
	r.t.Helper()
	if _, err := r.db.Exec(`UPDATE app_effects SET state = 'pending', error_code = NULL, error_params = NULL, lease_until = NULL WHERE id = ?`, effect); err != nil {
		r.t.Fatal(err)
	}
}

func (r *replyRig) effectsPath() string {
	return r.appsPath(fmt.Sprintf("/%d/effects", r.app.ID))
}

func (r *replyRig) ledger() string {
	r.t.Helper()
	var state string
	if err := r.db.QueryRow(`SELECT coalesce(max(state), '') FROM integration_sends WHERE app_id = ?`, r.app.ID).Scan(&state); err != nil {
		r.t.Fatal(err)
	}
	return state
}

func TestAWhatsAppReplyIsSentOnceToTheNumberItCameFromAndStampsTheRecord(t *testing.T) {
	r := newReplyRig(t, map[string]string{"whatsapp_phone_number_id": "12345"})
	record := r.whatsApp("wamid.in", "15551234567", "")
	expect(t, r.reply(record, "thanks, on our way"), http.StatusOK)
	r.settled("done")
	calls := r.graph.requests()
	if len(calls) != 1 {
		t.Fatalf("%d requests", len(calls))
	}
	c := calls[0]
	text, _ := c.body["text"].(map[string]any)
	if c.path != "/"+MetaGraphVersion+"/12345/messages" || c.authorization != "Bearer "+strings.Repeat("a", 50) || c.body["to"] != "15551234567" || hasRecipient(c.body) ||
		c.body["messaging_product"] != "whatsapp" || c.body["type"] != "text" || text["body"] != "thanks, on our way" {
		t.Fatalf("request: %+v", c)
	}
	var sent string
	var history int
	if err := r.db.QueryRow(`SELECT json_extract(data, '$.sent') FROM records WHERE id = ?`, record).Scan(&sent); err != nil || sent == "" {
		t.Fatalf("sent: %q %v", sent, err)
	}
	if err := r.db.QueryRow(`SELECT count(*) FROM record_history WHERE record_id = ? AND action = 'message.sent' AND system = ?`, record, fmt.Sprintf("integration:%d", r.in.ID)).Scan(&history); err != nil || history != 1 {
		t.Fatalf("history %d: %v", history, err)
	}
	if r.ledger() != "sent" {
		t.Fatalf("ledger %q", r.ledger())
	}
	var audited int
	if err := r.db.QueryRow(`SELECT count(*) FROM audit_events WHERE details LIKE ? OR details LIKE ? OR details LIKE ?`, "%thanks, on our way%", "%15551234567%", "%"+strings.Repeat("a", 50)+"%").Scan(&audited); err != nil || audited != 0 {
		t.Fatalf("the reply reached the audit log: %d %v", audited, err)
	}
	for _, secret := range []string{"thanks, on our way", "15551234567", strings.Repeat("a", 50)} {
		if strings.Contains(r.logs.String(), secret) {
			t.Fatalf("%q reached the log", secret)
		}
	}
}

func TestAReplyToARecordWhoseAddressWasEditedSendsNothing(t *testing.T) {
	r := newReplyRig(t, map[string]string{"whatsapp_phone_number_id": "12345"})
	record := r.whatsApp("wamid.in", "15551234567", "")
	if _, err := r.db.Exec(`UPDATE records SET data = json_set(data, '$.sender', '+15559999999') WHERE id = ?`, record); err != nil {
		t.Fatal(err)
	}
	expect(t, r.reply(record, "hello"), http.StatusOK)
	e := r.settled("failed")
	if e.code != string(apierr.CodeIntegrationMessageRefused) || len(r.graph.requests()) != 0 {
		t.Fatalf("entry %+v, %d requests", e, len(r.graph.requests()))
	}
}

func TestAnInstagramRecordAndAMalformedBusinessScopedIDAreRefusedWithTheirOwnCodesAndNothingIsSent(t *testing.T) {
	r := newReplyRig(t, map[string]string{"whatsapp_phone_number_id": "12345", "instagram_account_id": "67890"})
	for _, tc := range []struct {
		name   string
		record func() int64
		code   apierr.Code
		ledger string
	}{
		{"instagram", func() int64 { return r.instagram("ig.in") }, apierr.CodeIntegrationInstagramReply, ""},
		{"malformed business scoped", func() int64 { return r.whatsApp("wamid.bsuid", "", "abc") }, apierr.CodeIntegrationMessageRefused, "failed"},
	} {
		record := tc.record()
		expect(t, r.reply(record, "hello"), http.StatusOK)
		e := r.settled("failed")
		if e.code != string(tc.code) {
			t.Fatalf("%s: entry %+v", tc.name, e)
		}
		if n := len(r.graph.requests()); n != 0 {
			t.Fatalf("%s: %d requests left", tc.name, n)
		}
		if r.ledger() != tc.ledger {
			t.Fatalf("%s: ledger %q", tc.name, r.ledger())
		}
		if _, err := r.db.Exec(`DELETE FROM integration_sends`); err != nil {
			t.Fatal(err)
		}
		if _, err := r.db.Exec(`DELETE FROM app_effects`); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAnAnswerLostAfterTheProviderActedIsUnknownAndNeverSentAgain(t *testing.T) {
	r := newReplyRig(t, map[string]string{"whatsapp_phone_number_id": "12345"})
	record := r.whatsApp("wamid.in", "15551234567", "")
	r.graph.setMode("drop")
	expect(t, r.reply(record, "hello"), http.StatusOK)
	e := r.settled("failed")
	if e.code != string(apierr.CodeIntegrationOutcomeUnknown) || len(r.graph.requests()) != 1 || r.ledger() != "unknown" {
		t.Fatalf("entry %+v, %d requests, ledger %q", e, len(r.graph.requests()), r.ledger())
	}
	r.graph.setMode("ok")
	expectCode(t, r.owner.do(http.MethodPost, r.appsPath(fmt.Sprintf("/%d/effects/%d/retry", r.app.ID, e.id)), map[string]any{}), http.StatusConflict, string(apierr.CodeAppEffectNotRetryable))
	r.replay(e.id)
	again := r.settled("failed")
	if again.code != string(apierr.CodeIntegrationOutcomeUnknown) || len(r.graph.requests()) != 1 {
		t.Fatalf("after a manual retry: entry %+v, %d requests", again, len(r.graph.requests()))
	}
	var sent any
	if err := r.db.QueryRow(`SELECT json_extract(data, '$.sent') FROM records WHERE id = ?`, record).Scan(&sent); err != nil || sent != nil {
		t.Fatalf("an unknown outcome stamped the record: %v %v", sent, err)
	}
}

func TestADefiniteRefusalByWhatsAppFailsTheEntryAndIsNotRepeated(t *testing.T) {
	for _, tc := range []struct{ mode, code string }{
		{"closed", string(apierr.CodeIntegrationMessageWindowClosed)},
		{"token", string(apierr.CodeIntegrationCredentialsRefused)},
	} {
		r := newReplyRig(t, map[string]string{"whatsapp_phone_number_id": "12345"})
		record := r.whatsApp("wamid.in", "15551234567", "")
		r.graph.setMode(tc.mode)
		expect(t, r.reply(record, "hello"), http.StatusOK)
		e := r.settled("failed")
		if e.code != tc.code || len(r.graph.requests()) != 1 || r.ledger() != "failed" {
			t.Fatalf("%s: entry %+v, %d requests, ledger %q", tc.mode, e, len(r.graph.requests()), r.ledger())
		}
		r.graph.setMode("ok")
		r.replay(e.id)
		again := r.settled("failed")
		if again.id != e.id || len(r.graph.requests()) != 1 || r.ledger() != "failed" {
			t.Fatalf("%s: after a replay: entry %+v, %d requests, ledger %q", tc.mode, again, len(r.graph.requests()), r.ledger())
		}
	}
}

func TestAReplyIsNotQueuedWhenTheIntegrationLostTheSpaceAfterPublishing(t *testing.T) {
	r := newReplyRig(t, map[string]string{"whatsapp_phone_number_id": "12345"})
	record := r.whatsApp("wamid.in", "15551234567", "")
	if _, err := r.db.Exec(`DELETE FROM integration_spaces WHERE integration_id = ?`, r.in.ID); err != nil {
		t.Fatal(err)
	}
	expectCode(t, r.reply(record, "hello"), http.StatusConflict, string(apierr.CodeAppIntegrationUnapproved))
	var queued int
	if err := r.db.QueryRow(`SELECT count(*) FROM app_effects WHERE app_id = ?`, r.app.ID).Scan(&queued); err != nil || queued != 0 {
		t.Fatalf("%d effects were queued without the integration's space: %v", queued, err)
	}
	if n := len(r.graph.requests()); n != 0 {
		t.Fatalf("%d requests left without the integration's space", n)
	}
}

func TestAReplyAppIsNotPublishedWithAnIntegrationWhoseChannelItsFieldCannotHold(t *testing.T) {
	r := newReplyRig(t, map[string]string{"whatsapp_phone_number_id": "12345"})
	instagramOnly := r.connect("instagram", map[string]string{"instagram_account_id": "67890"}, strings.Repeat("fedcba9876543210", 2))
	r.appJSON = strings.Replace(replyApp, `"options": ["whatsapp", "instagram"]`, `"options": ["whatsapp"]`, 1)
	app := r.draft("Instagram inbox")
	r.request(app, instagramOnly.ID)
	rec := r.owner.do(http.MethodPost, r.appsPath(fmt.Sprintf("/%d/publish", app.ID)), map[string]any{"version": app.Version, "acknowledge": []any{}})
	expectCode(t, rec, http.StatusConflict, string(apierr.CodeAppReplyChannel))
}

func TestAnUnknownOutcomeIsKeptWhenTheAddressIsEditedBeforeTheEntryIsTakenAgain(t *testing.T) {
	r := newReplyRig(t, map[string]string{"whatsapp_phone_number_id": "12345"})
	record := r.whatsApp("wamid.in", "15551234567", "")
	r.graph.setMode("drop")
	expect(t, r.reply(record, "hello"), http.StatusOK)
	e := r.settled("failed")
	if _, err := r.db.Exec(`UPDATE records SET data = json_set(data, '$.sender', '+15559999999') WHERE id = ?`, record); err != nil {
		t.Fatal(err)
	}
	r.graph.setMode("ok")
	r.replay(e.id)
	again := r.settled("failed")
	if again.code != string(apierr.CodeIntegrationOutcomeUnknown) || len(r.graph.requests()) != 1 || r.ledger() != "unknown" {
		t.Fatalf("entry %+v, %d requests, ledger %q", again, len(r.graph.requests()), r.ledger())
	}
}

func TestAnEntryWhoseSendEndedIsNotRetryableAndKeepsItsError(t *testing.T) {
	for _, tc := range []struct{ mode, code string }{
		{"drop", string(apierr.CodeIntegrationOutcomeUnknown)},
		{"token", string(apierr.CodeIntegrationCredentialsRefused)},
		{"closed", string(apierr.CodeIntegrationMessageWindowClosed)},
	} {
		r := newReplyRig(t, map[string]string{"whatsapp_phone_number_id": "12345"})
		record := r.whatsApp("wamid.in", "15551234567", "")
		r.graph.setMode(tc.mode)
		expect(t, r.reply(record, "hello"), http.StatusOK)
		e := r.settled("failed")
		list := r.owner.do(http.MethodGet, r.effectsPath(), nil)
		expect(t, list, http.StatusOK)
		view := decode[apps.EffectList](t, list)
		if len(view.Effects) != 1 || view.Effects[0].CanRetry {
			t.Fatalf("%s: %+v", tc.mode, view.Effects)
		}
		expectCode(t, r.owner.do(http.MethodPost, r.appsPath(fmt.Sprintf("/%d/effects/%d/retry", r.app.ID, e.id)), map[string]any{}), http.StatusConflict, string(apierr.CodeAppEffectNotRetryable))
		after := r.entry()
		if after.state != "failed" || after.code != tc.code || len(r.graph.requests()) != 1 {
			t.Fatalf("%s: entry %+v, %d requests", tc.mode, after, len(r.graph.requests()))
		}
	}
}

func TestAnEntryThatFailedBeforeAnyRequestCanStillBeRetried(t *testing.T) {
	r := newReplyRig(t, map[string]string{"whatsapp_phone_number_id": "12345"})
	record := r.whatsApp("wamid.in", "15551234567", "")
	if _, err := r.db.Exec(`UPDATE records SET data = json_set(data, '$.sender', '+15559999999') WHERE id = ?`, record); err != nil {
		t.Fatal(err)
	}
	expect(t, r.reply(record, "hello"), http.StatusOK)
	e := r.settled("failed")
	view := decode[apps.EffectList](t, r.owner.do(http.MethodGet, r.effectsPath(), nil))
	if len(view.Effects) != 1 || !view.Effects[0].CanRetry {
		t.Fatalf("%+v", view.Effects)
	}
	expect(t, r.owner.do(http.MethodPost, r.appsPath(fmt.Sprintf("/%d/effects/%d/retry", r.app.ID, e.id)), map[string]any{}), http.StatusOK)
}

func TestSendingTheReplyAgainAfterAnUnknownOutcomeNeedsEditedText(t *testing.T) {
	r := newReplyRig(t, map[string]string{"whatsapp_phone_number_id": "12345"})
	record := r.whatsApp("wamid.in", "15551234567", "")
	r.graph.setMode("drop")
	expect(t, r.reply(record, "hello"), http.StatusOK)
	first := r.settled("failed")
	r.graph.setMode("ok")
	expect(t, r.reply(record, "hello"), http.StatusOK)
	time.Sleep(300 * time.Millisecond)
	if r.entry().id != first.id || len(r.graph.requests()) != 1 {
		t.Fatalf("the same text queued a send: entry %+v, %d requests", r.entry(), len(r.graph.requests()))
	}
	expect(t, r.reply(record, "hello again"), http.StatusOK)
	second := r.settled("done")
	if second.id == first.id || len(r.graph.requests()) != 2 {
		t.Fatalf("edited text: entry %+v, %d requests", second, len(r.graph.requests()))
	}
}

func TestAReplyIsNotSentWhenTheApprovalWasRevokedAfterTheSendWasReserved(t *testing.T) {
	r := newReplyRig(t, map[string]string{"whatsapp_phone_number_id": "12345"})
	record := r.whatsApp("wamid.in", "15551234567", "")
	if _, err := r.db.Exec(`CREATE TRIGGER revoke_after_reserve AFTER INSERT ON integration_sends BEGIN
		UPDATE app_integration_approvals SET status = 'revoked', integration_id = NULL; END`); err != nil {
		t.Fatal(err)
	}
	expect(t, r.reply(record, "hello"), http.StatusOK)
	e := r.settled("failed")
	if e.code != string(apierr.CodeIntegrationUnavailable) || len(r.graph.requests()) != 0 || r.ledger() != "" {
		t.Fatalf("entry %+v, %d requests, ledger %q", e, len(r.graph.requests()), r.ledger())
	}
	view := decode[apps.EffectList](t, r.owner.do(http.MethodGet, r.effectsPath(), nil))
	if len(view.Effects) != 1 || !view.Effects[0].CanRetry {
		t.Fatalf("an entry that sent nothing can be retried: %+v", view.Effects)
	}
}

func TestTheReplyTextOfThePressIsTheOneSentWhateverTheRecordSaysAfterwards(t *testing.T) {
	r := newReplyRig(t, map[string]string{"whatsapp_phone_number_id": "12345"})
	record := r.whatsApp("wamid.in", "15551234567", "")
	if _, err := r.db.Exec(`CREATE TRIGGER edit_after_reserve AFTER INSERT ON integration_sends BEGIN
		UPDATE records SET data = json_set(data, '$.answer', 'corrected reply'); END`); err != nil {
		t.Fatal(err)
	}
	expect(t, r.reply(record, "original reply"), http.StatusOK)
	r.settled("done")
	calls := r.graph.requests()
	if len(calls) != 1 {
		t.Fatalf("%d requests", len(calls))
	}
	text, _ := calls[0].body["text"].(map[string]any)
	if text["body"] != "original reply" {
		t.Fatalf("sent %v", text["body"])
	}
}

func TestAReplyWaitsForADisabledActorWhoseAccountWasDisabledAfterTheSendWasReserved(t *testing.T) {
	r := newReplyRig(t, map[string]string{"whatsapp_phone_number_id": "12345"})
	record := r.whatsApp("wamid.in", "15551234567", "")
	if _, err := r.db.Exec(`CREATE TRIGGER disable_after_reserve AFTER INSERT ON integration_sends BEGIN
		UPDATE users SET disabled_at = '2026-01-01T00:00:00Z'; END`); err != nil {
		t.Fatal(err)
	}
	expect(t, r.reply(record, "hello"), http.StatusOK)
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		var off int
		if err := r.db.QueryRow(`SELECT count(*) FROM users WHERE disabled_at IS NOT NULL`).Scan(&off); err != nil || off > 0 {
			break
		}
	}
	time.Sleep(400 * time.Millisecond)
	held := r.entry()
	if held.state != "pending" || held.code != "" || len(r.graph.requests()) != 0 || r.ledger() != "" {
		t.Fatalf("entry %+v, %d requests, ledger %q", held, len(r.graph.requests()), r.ledger())
	}
	for _, stmt := range []string{`DROP TRIGGER disable_after_reserve`, `UPDATE users SET disabled_at = NULL`, `UPDATE app_effects SET next_attempt_at = '2000-01-01T00:00:00Z'`} {
		if _, err := r.db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	r.settled("done")
	if len(r.graph.requests()) != 1 || r.ledger() != "sent" {
		t.Fatalf("%d requests, ledger %q", len(r.graph.requests()), r.ledger())
	}
}

func TestAReplyWaitsForAnActorWhoIsEnabledAgainBeforeTheReleaseIsLooked(t *testing.T) {
	r := newReplyRig(t, map[string]string{"whatsapp_phone_number_id": "12345"})
	record := r.whatsApp("wamid.in", "15551234567", "")
	for _, stmt := range []string{
		`CREATE TABLE release_probe (n INTEGER)`,
		`CREATE TRIGGER disable_after_reserve AFTER INSERT ON integration_sends BEGIN
			UPDATE users SET disabled_at = '2026-01-01T00:00:00Z'; END`,
		`CREATE TRIGGER enable_after_release AFTER DELETE ON integration_sends BEGIN
			UPDATE users SET disabled_at = NULL; INSERT INTO release_probe VALUES (1); END`,
	} {
		if _, err := r.db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	expect(t, r.reply(record, "hello"), http.StatusOK)
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		var released int
		if err := r.db.QueryRow(`SELECT count(*) FROM release_probe`).Scan(&released); err != nil || released > 0 {
			break
		}
	}
	time.Sleep(400 * time.Millisecond)
	held := r.entry()
	if held.state != "pending" || held.code != "" || len(r.graph.requests()) != 0 || r.ledger() != "" {
		t.Fatalf("entry %+v, %d requests, ledger %q", held, len(r.graph.requests()), r.ledger())
	}
	for _, stmt := range []string{`DROP TRIGGER disable_after_reserve`, `DROP TRIGGER enable_after_release`, `UPDATE app_effects SET next_attempt_at = '2000-01-01T00:00:00Z'`} {
		if _, err := r.db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	r.settled("done")
	if len(r.graph.requests()) != 1 || r.ledger() != "sent" {
		t.Fatalf("%d requests, ledger %q", len(r.graph.requests()), r.ledger())
	}
}

func TestATransientFailureReleasingTheReservationOfAReplyThatSentNothingIsRetried(t *testing.T) {
	r := newReplyRig(t, map[string]string{"whatsapp_phone_number_id": "12345"})
	record := r.whatsApp("wamid.in", "15551234567", "")
	for _, stmt := range []string{
		`CREATE TABLE release_probe (n INTEGER)`,
		`CREATE TRIGGER revoke_after_reserve AFTER INSERT ON integration_sends BEGIN
			UPDATE app_integration_approvals SET status = 'revoked', integration_id = NULL; END`,
		`CREATE TRIGGER locked_release BEFORE DELETE ON integration_sends WHEN (SELECT count(*) FROM release_probe) < 2 BEGIN
			INSERT INTO release_probe VALUES (1); SELECT RAISE(FAIL, 'database is locked'); END`,
	} {
		if _, err := r.db.Exec(stmt); err != nil {
			t.Fatal(err)
		}
	}
	expect(t, r.reply(record, "hello"), http.StatusOK)
	e := r.settled("failed")
	if e.code != string(apierr.CodeIntegrationUnavailable) || len(r.graph.requests()) != 0 || r.ledger() != "" {
		t.Fatalf("entry %+v, %d requests, ledger %q", e, len(r.graph.requests()), r.ledger())
	}
	view := decode[apps.EffectList](t, r.owner.do(http.MethodGet, r.effectsPath(), nil))
	if len(view.Effects) != 1 || !view.Effects[0].CanRetry {
		t.Fatalf("an entry that sent nothing can be retried: %+v", view.Effects)
	}
}

func TestAReplyThatTheAdapterRefusedBeforeAnyRequestCanBeRetried(t *testing.T) {
	r := newReplyRig(t, map[string]string{"whatsapp_phone_number_id": "12345"})
	record := r.whatsApp("wamid.in", "15551234567", "")
	r.beforeSend(func() {
		if _, err := r.db.Exec(`UPDATE integrations SET disabled_at = '2026-01-01T00:00:00Z' WHERE id = ?`, r.in.ID); err != nil {
			t.Error(err)
		}
	})
	expect(t, r.reply(record, "hello"), http.StatusOK)
	e := r.settled("failed")
	if e.code != string(apierr.CodeIntegrationUnavailable) || len(r.graph.requests()) != 0 || r.ledger() != "" {
		t.Fatalf("entry %+v, %d requests, ledger %q", e, len(r.graph.requests()), r.ledger())
	}
	view := decode[apps.EffectList](t, r.owner.do(http.MethodGet, r.effectsPath(), nil))
	if len(view.Effects) != 1 || !view.Effects[0].CanRetry {
		t.Fatalf("an entry that sent nothing can be retried: %+v", view.Effects)
	}
	r.beforeSend(nil)
	if _, err := r.db.Exec(`UPDATE integrations SET disabled_at = NULL WHERE id = ?`, r.in.ID); err != nil {
		t.Fatal(err)
	}
	expect(t, r.owner.do(http.MethodPost, r.appsPath(fmt.Sprintf("/%d/effects/%d/retry", r.app.ID, e.id)), map[string]any{}), http.StatusOK)
	r.settled("done")
	if len(r.graph.requests()) != 1 || r.ledger() != "sent" {
		t.Fatalf("%d requests, ledger %q", len(r.graph.requests()), r.ledger())
	}
}

const businessScopedID = "US.13491208655302741918"

const providerEchoMarker = "provider-echo-marker-7731"

func TestAReplyToABusinessScopedContactIsSentOnceToItsIDAndStampsTheRecord(t *testing.T) {
	r := newReplyRig(t, map[string]string{"whatsapp_phone_number_id": "12345"})
	record := r.whatsApp("wamid.bsuid", "", businessScopedID)
	expect(t, r.reply(record, "thanks, on our way"), http.StatusOK)
	r.settled("done")
	calls := r.graph.requests()
	if len(calls) != 1 {
		t.Fatalf("%d requests", len(calls))
	}
	c := calls[0]
	text, _ := c.body["text"].(map[string]any)
	_, hasTo := c.body["to"]
	if c.path != "/"+MetaGraphVersion+"/12345/messages" || c.authorization != "Bearer "+strings.Repeat("a", 50) || hasTo || c.body["recipient"] != businessScopedID ||
		c.body["recipient_type"] != "individual" || c.body["messaging_product"] != "whatsapp" || c.body["type"] != "text" || text["body"] != "thanks, on our way" {
		t.Fatalf("request: %+v", c)
	}
	var sent string
	if err := r.db.QueryRow(`SELECT json_extract(data, '$.sent') FROM records WHERE id = ?`, record).Scan(&sent); err != nil || sent == "" {
		t.Fatalf("sent: %q %v", sent, err)
	}
	if r.ledger() != "sent" {
		t.Fatalf("ledger %q", r.ledger())
	}
	for _, secret := range []string{"thanks, on our way", businessScopedID, strings.Repeat("a", 50), providerEchoMarker} {
		if strings.Contains(r.logs.String(), secret) {
			t.Fatalf("%q reached the log", secret)
		}
		var audited int
		if err := r.db.QueryRow(`SELECT count(*) FROM audit_events WHERE details LIKE ?`, "%"+secret+"%").Scan(&audited); err != nil || audited != 0 {
			t.Fatalf("%q reached the audit log: %d %v", secret, audited, err)
		}
	}
	r.replay(r.entry().id)
	r.settled("done")
	if n := len(r.graph.requests()); n != 1 {
		t.Fatalf("a replay sent again: %d requests", n)
	}
}

func TestABusinessScopedReplyTheProviderEndedIsNotSentAgain(t *testing.T) {
	for _, tc := range []struct{ mode, code, ledger string }{
		{"closed", string(apierr.CodeIntegrationMessageWindowClosed), "failed"},
		{"unsupported", string(apierr.CodeIntegrationBusinessScopedReply), "failed"},
		{"token", string(apierr.CodeIntegrationCredentialsRefused), "failed"},
		{"drop", string(apierr.CodeIntegrationOutcomeUnknown), "unknown"},
	} {
		r := newReplyRig(t, map[string]string{"whatsapp_phone_number_id": "12345"})
		record := r.whatsApp("wamid.bsuid", "", businessScopedID)
		r.graph.setMode(tc.mode)
		expect(t, r.reply(record, "hello"), http.StatusOK)
		e := r.settled("failed")
		if e.code != tc.code || len(r.graph.requests()) != 1 || r.ledger() != tc.ledger {
			t.Fatalf("%s: entry %+v, %d requests, ledger %q", tc.mode, e, len(r.graph.requests()), r.ledger())
		}
		view := decode[apps.EffectList](t, r.owner.do(http.MethodGet, r.effectsPath(), nil))
		if len(view.Effects) != 1 || view.Effects[0].CanRetry {
			t.Fatalf("%s: %+v", tc.mode, view.Effects)
		}
		expectCode(t, r.owner.do(http.MethodPost, r.appsPath(fmt.Sprintf("/%d/effects/%d/retry", r.app.ID, e.id)), map[string]any{}), http.StatusConflict, string(apierr.CodeAppEffectNotRetryable))
		r.graph.setMode("ok")
		r.replay(e.id)
		r.settled("failed")
		if n := len(r.graph.requests()); n != 1 {
			t.Fatalf("%s: a replay sent again: %d requests", tc.mode, n)
		}
		var sent any
		if err := r.db.QueryRow(`SELECT json_extract(data, '$.sent') FROM records WHERE id = ?`, record).Scan(&sent); err != nil || sent != nil {
			t.Fatalf("%s: a failed reply stamped the record: %v %v", tc.mode, sent, err)
		}
	}
}

func TestAReplyToARecordWhoseBusinessScopedAddressWasEditedSendsNothing(t *testing.T) {
	r := newReplyRig(t, map[string]string{"whatsapp_phone_number_id": "12345"})
	record := r.whatsApp("wamid.bsuid", "", businessScopedID)
	for _, other := range []string{"bsuid:BR.99999999999", "+15559999999"} {
		if _, err := r.db.Exec(`UPDATE records SET data = json_set(data, '$.sender', ?) WHERE id = ?`, other, record); err != nil {
			t.Fatal(err)
		}
		expect(t, r.reply(record, "hello "+other), http.StatusOK)
		e := r.settled("failed")
		if e.code != string(apierr.CodeIntegrationMessageRefused) || len(r.graph.requests()) != 0 {
			t.Fatalf("%s: entry %+v, %d requests", other, e, len(r.graph.requests()))
		}
		if _, err := r.db.Exec(`DELETE FROM app_effects`); err != nil {
			t.Fatal(err)
		}
	}
}

func TestAReplyToABusinessScopedContactReachesNothingThroughAnotherWorkspaceOrAnUnallowedSpace(t *testing.T) {
	r := newReplyRig(t, map[string]string{"whatsapp_phone_number_id": "12345"})
	req := msgsend.Request{WorkspaceID: r.ws, IntegrationID: r.in.ID, SpaceID: r.space, Channel: "whatsapp", To: "bsuid:" + businessScopedID, Text: "hello"}
	other := req
	other.WorkspaceID++
	elsewhere := req
	elsewhere.SpaceID++
	for name, bad := range map[string]msgsend.Request{"another workspace": other, "a space the integration isn't allowed in": elsewhere} {
		if _, err := r.svc.SendMessage(context.Background(), bad); err == nil {
			t.Fatalf("%s accepted", name)
		}
	}
	if n := len(r.graph.requests()); n != 0 {
		t.Fatalf("%d requests left", n)
	}
	if _, err := r.svc.SendMessage(context.Background(), req); err != nil || len(r.graph.requests()) != 1 {
		t.Fatalf("the allowed send: %v, %d requests", err, len(r.graph.requests()))
	}
}

func TestABusinessScopedContactWithTheLongestDocumentedIDIsReceivedAndRepliedTo(t *testing.T) {
	r := newReplyRig(t, map[string]string{"whatsapp_phone_number_id": "12345"})
	user := "US." + strings.Repeat("a", 128)
	parent := "US.ENT." + strings.Repeat("B", 128)
	for name, deliver := range map[string]func(string) int64{
		"the ID alone":                   func(id string) int64 { return r.whatsApp(id, "", user) },
		"the ID with its parent's field": func(id string) int64 { return r.whatsAppWithParent(id, user, parent) },
	} {
		record := deliver("wamid." + strings.ReplaceAll(name, " ", "")[:8])
		var sender string
		if err := r.db.QueryRow(`SELECT json_extract(data, '$.sender') FROM records WHERE id = ?`, record).Scan(&sender); err != nil || sender != "bsuid:"+user {
			t.Fatalf("%s: received sender %q: %v", name, sender, err)
		}
		before := len(r.graph.requests())
		expect(t, r.reply(record, "hello"), http.StatusOK)
		r.settled("done")
		calls := r.graph.requests()
		if len(calls) != before+1 || calls[before].body["recipient"] != user || hasTo(calls[before].body) {
			t.Fatalf("%s: %d requests, last %+v", name, len(calls), calls[len(calls)-1])
		}
		if _, err := r.db.Exec(`DELETE FROM app_effects`); err != nil {
			t.Fatal(err)
		}
	}
}

func hasTo(body map[string]any) bool {
	_, ok := body["to"]
	return ok
}

func TestTheWhatsAppNumberOfAnIntegrationThatHoldsABusinessScopedReceiptCannotBeChanged(t *testing.T) {
	r := newReplyRig(t, map[string]string{"whatsapp_phone_number_id": "12345"})
	record := r.whatsApp("wamid.bsuid", "", businessScopedID)
	path := wsPath(r.ws, fmt.Sprintf("integrations/%d", r.in.ID))
	for _, number := range []string{"67890", ""} {
		rec := r.owner.do(http.MethodPatch, path, map[string]any{"settings": map[string]string{"whatsapp_phone_number_id": number, "graph_version": MetaGraphVersion}})
		expectCode(t, rec, http.StatusBadRequest, string(apierr.CodeIntegrationSettingInvalid))
	}
	expect(t, r.reply(record, "hello"), http.StatusOK)
	r.settled("done")
	if calls := r.graph.requests(); len(calls) != 1 || calls[0].path != "/"+MetaGraphVersion+"/12345/messages" {
		t.Fatalf("requests: %+v", calls)
	}
}
