package integrations

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/inbound"
	"taskto.ai/taskto/internal/integrations/testprovider"
	"taskto.ai/taskto/internal/ratelimit"
)

func TestMetaSignatureAndNormalization(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	secret := strings.Repeat("0123456789abcdef", 2)
	body := []byte(fmt.Sprintf(`{"object":"whatsapp_business_account","entry":[{"changes":[{"field":"messages","value":{"metadata":{"phone_number_id":"12345"},"contacts":[{"wa_id":"15551234567","profile":{"name":"Alice"}}],"messages":[{"id":"wamid.test","from":"15551234567","timestamp":"%d","type":"text","text":{"body":"hello"}}]}}]}]}`, now.Unix()))
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write(body)
	h := http.Header{"X-Hub-Signature-256": []string{"sha256=" + hex.EncodeToString(mac.Sum(nil))}}
	if err := (meta{}).VerifyWebhook(h, body, WebhookSecrets{Previous: Secret(secret)}, now); err != nil {
		t.Fatal(err)
	}
	if err := (meta{}).VerifyWebhook(h, body, WebhookSecrets{Current: Secret(strings.Repeat("f", 32))}, now); err == nil {
		t.Fatal("wrong signature accepted")
	}
	receiver := metaReceiver{settings: map[string]string{"whatsapp_phone_number_id": "12345"}, now: now}
	msgs, ok := receiver.NormalizeMessages(body)
	if !ok || len(msgs) != 1 || msgs[0].Body != "hello" || msgs[0].FromName != "Alice" || msgs[0].ThreadKey != "wa:15551234567" {
		t.Fatalf("messages: %+v", msgs)
	}
	idOnly := bytes.ReplaceAll(body, []byte(`"from":"15551234567"`), []byte(`"from_user_id":"US.synthetic"`))
	idOnly = bytes.ReplaceAll(idOnly, []byte(`"wa_id":"15551234567"`), []byte(`"user_id":"US.synthetic"`))
	msgs, ok = receiver.NormalizeMessages(idOnly)
	if !ok || len(msgs) != 1 || msgs[0].FromAddress != "bsuid:US.synthetic" || msgs[0].ThreadKey != "wa:bsuid:US.synthetic" || msgs[0].FromName != "Alice" || msgs[0].Check() != nil {
		t.Fatalf("business-scoped sender: %+v", msgs)
	}
	statusOnly := []byte(`{"object":"whatsapp_business_account","entry":[{"changes":[{"field":"messages","value":{"metadata":{"phone_number_id":"12345"},"statuses":[{"id":"wamid.one"}]}}]}]}`)
	if got, ok := receiver.NormalizeMessages(statusOnly); !ok || len(got) != 0 {
		t.Fatalf("status-only: %+v", got)
	}
	receiver.now = now.Add(8 * 24 * time.Hour)
	msgs, _ = receiver.NormalizeMessages(body)
	if len(msgs) != 0 {
		t.Fatal("old message accepted")
	}
	receiver.now = now
	receiver.settings["whatsapp_phone_number_id"] = "67890"
	msgs, _ = receiver.NormalizeMessages(body)
	if len(msgs) != 0 {
		t.Fatal("other number accepted")
	}
	delete(receiver.settings, "whatsapp_phone_number_id")
	withoutPhone := bytes.ReplaceAll(body, []byte(`"phone_number_id":"12345"`), []byte(`"phone_number_id":""`))
	if msgs, _ := receiver.NormalizeMessages(withoutPhone); len(msgs) != 0 {
		t.Fatal("WhatsApp delivery accepted without a configured phone")
	}
}
func TestMetaSubscription(t *testing.T) {
	q := url.Values{"hub.mode": {"subscribe"}, "hub.verify_token": {strings.Repeat("a", 32)}, "hub.challenge": {"123"}}
	if got, ok := (meta{}).VerifySubscription(q, Secret(strings.Repeat("a", 32))); !ok || got != "123" {
		t.Fatal("valid handshake refused")
	}
	q.Set("hub.challenge", "x")
	if _, ok := (meta{}).VerifySubscription(q, Secret(strings.Repeat("a", 32))); ok {
		t.Fatal("invalid challenge accepted")
	}
}

func TestMetaHookDeliveryAndHandshake(t *testing.T) {
	clock := testprovider.NewManualClock(time.Time{})
	e := newEnvWith(t, Options{PublicURL: hookOrigin, Now: clock.Now})
	if _, err := e.db.Exec(`CREATE TABLE written_messages (message_id INTEGER, app_id INTEGER, body TEXT, PRIMARY KEY (message_id, app_id))`); err != nil {
		t.Fatal(err)
	}
	writer := &fakeWriter{db: e.db}
	targets := &fakeTargets{apps: []inbound.Target{{AppID: 1, Slot: "inbox"}}}
	e.svc.UseMessages(writer, targets)
	owner, ws := e.setup()
	secret := strings.Repeat("0123456789abcdef", 2)
	create := func(name, key string) Integration {
		return e.create(owner, ws, map[string]any{"provider": "meta", "name": name, "settings": map[string]string{"whatsapp_phone_number_id": "12345", "graph_version": MetaGraphVersion}, "secrets": map[string]string{"access_token": strings.Repeat("a", 50), "webhook_secret": key}})
	}
	in := create("metaone", secret)
	expectCode(t, owner.do(http.MethodPatch, wsPath(ws, fmt.Sprintf("integrations/%d", in.ID)), map[string]any{
		"settings": map[string]string{"whatsapp_phone_number_id": "67890", "graph_version": MetaGraphVersion},
	}), http.StatusBadRequest, "integration_setting_invalid")
	other := create("metatwo", strings.Repeat("b", 32))
	if in.VerifyToken == nil || in.WebhookURL == nil {
		t.Fatal("missing handshake details")
	}
	path := strings.TrimPrefix(*in.WebhookURL, hookOrigin)
	request := func(method, path string, body []byte, key string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, bytes.NewReader(body))
		if key != "" {
			mac := hmac.New(sha256.New, []byte(key))
			_, _ = mac.Write(body)
			r.Header.Set("X-Hub-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
		}
		w := httptest.NewRecorder()
		e.h.ServeHTTP(w, r)
		return w
	}
	q := url.Values{"hub.mode": {"subscribe"}, "hub.verify_token": {*in.VerifyToken}, "hub.challenge": {"1234"}}
	if w := request("GET", path+"?"+q.Encode(), nil, ""); w.Code != 200 || w.Body.String() != "1234" {
		t.Fatalf("handshake %d %s", w.Code, w.Body.String())
	}
	validQuery := q.Encode()
	unknown := request("GET", HookPrefix+strings.Repeat("f", 32)+"?"+validQuery, nil, "")
	q.Set("hub.verify_token", "wrong")
	wrong := request("GET", path+"?"+q.Encode(), nil, "")
	if unknown.Code != 404 || wrong.Code != 404 || unknown.Body.String() != wrong.Body.String() {
		t.Fatal("handshake refusals differ")
	}
	q.Set("hub.verify_token", *in.VerifyToken)
	q.Set("hub.challenge", "bad")
	if w := request("GET", path+"?"+q.Encode(), nil, ""); w.Code != 404 || w.Body.String() != wrong.Body.String() {
		t.Fatal("invalid challenge accepted")
	}
	if _, err := e.db.Exec(`UPDATE integrations SET disabled_at = '2026-01-01' WHERE id = ?`, in.ID); err != nil {
		t.Fatal(err)
	}
	if w := request("GET", path+"?"+validQuery, nil, ""); w.Code != 404 || w.Body.String() != wrong.Body.String() {
		t.Fatal("disabled handshake accepted")
	}
	if _, err := e.db.Exec(`UPDATE integrations SET disabled_at = NULL WHERE id = ?`, in.ID); err != nil {
		t.Fatal(err)
	}
	q.Set("hub.verify_token", "wrong")
	e.svc.hookVerifyIP = ratelimit.New(1, time.Minute, clock.Now)
	if w := request("GET", path+"?"+q.Encode(), nil, ""); w.Code != 404 {
		t.Fatalf("wrong token: %d", w.Code)
	}
	if w := request("GET", path+"?"+q.Encode(), nil, ""); w.Code != http.StatusTooManyRequests {
		t.Fatalf("verification was not rate-limited: %d", w.Code)
	}
	unknownBody := []byte(`{"object":"unrecognized","entry":[]}`)
	if w := request("POST", path, unknownBody, secret); w.Code != http.StatusOK {
		t.Fatalf("unknown object: %d", w.Code)
	}
	var unknownCount int
	if err := e.db.QueryRow(`SELECT count(*) FROM integration_messages WHERE integration_id = ?`, in.ID).Scan(&unknownCount); err != nil || unknownCount != 0 {
		t.Fatalf("unknown object stored: %d %v", unknownCount, err)
	}
	body := []byte(fmt.Sprintf(`{"object":"whatsapp_business_account","entry":[{"changes":[{"field":"messages","value":{"metadata":{"phone_number_id":"12345"},"messages":[{"id":"wamid.one","from":"15551234567","timestamp":"%d","type":"text","text":{"body":"hello"}}]}}]}]}`, clock.Now().Unix()))
	if w := request("POST", strings.TrimPrefix(*other.WebhookURL, hookOrigin), body, secret); w.Code != 404 {
		t.Fatalf("cross-secret: %d", w.Code)
	}
	for range 2 {
		if w := request("POST", path, body, secret); w.Code != 200 {
			t.Fatalf("delivery: %d %s", w.Code, w.Body.String())
		}
	}
	e.svc.drainMessages(context.Background())
	if len(writer.called()) != 1 || writer.called()[0].Message.Body != "hello" {
		t.Fatalf("writer calls: %+v", writer.called())
	}
	var count int
	if err := e.db.QueryRow(`SELECT count(*) FROM integration_messages WHERE integration_id = ?`, in.ID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("replay count %d: %v", count, err)
	}
	var large strings.Builder
	large.WriteString(`{"object":"whatsapp_business_account","entry":[{"changes":[{"field":"messages","value":{"metadata":{"phone_number_id":"12345"},"messages":[`)
	for i := range 101 {
		if i > 0 {
			large.WriteByte(',')
		}
		fmt.Fprintf(&large, `{"id":"wamid.batch.%d","from":"15551234567","timestamp":"%d","type":"text","text":{"body":"%s"}}`, i, clock.Now().Unix(), strings.Repeat("x", 3000))
	}
	large.WriteString(`]}}]}]}`)
	for range 2 {
		if w := request("POST", path, []byte(large.String()), secret); w.Code != http.StatusOK {
			t.Fatalf("large delivery: %d %s", w.Code, w.Body.String())
		}
	}
	if err := e.db.QueryRow(`SELECT count(*) FROM integration_messages WHERE integration_id = ?`, in.ID).Scan(&count); err != nil || count != 102 {
		t.Fatalf("large delivery replay count %d: %v", count, err)
	}
	if _, err := e.db.Exec(`UPDATE integration_secrets SET sealed = ? WHERE integration_id = ? AND name = ?`, []byte("invalid"), in.ID, metaVerifyToken); err != nil {
		t.Fatal(err)
	}
	expect(t, owner.do(http.MethodGet, wsPath(ws, "integrations"), nil), http.StatusOK)

}

func TestInstagramNormalization(t *testing.T) {
	now := time.Date(2026, 12, 2, 12, 0, 0, 123000000, time.UTC)
	receiver := metaReceiver{settings: map[string]string{"instagram_account_id": "12345"}, now: now}
	body := []byte(fmt.Sprintf(`{"object":"instagram","entry":[{"id":"12345","messaging":[{"sender":{"id":"98765"},"timestamp":%d,"message":{"mid":"dm.1","text":"hello"}},{"sender":{"id":"98765"},"timestamp":%d,"message":{"mid":"dm.2","attachments":[{}]}},{"sender":{"id":"98765"},"timestamp":%d,"message":{"mid":"echo","is_echo":true}},{"sender":{"id":"98765"},"timestamp":%d,"message":{"mid":"deleted","is_deleted":true}},{"read":{}},{"reaction":{}}]},{"id":"99999","messaging":[{"sender":{"id":"98765"},"timestamp":%d,"message":{"mid":"other","text":"wrong"}}]}]}`, now.UnixMilli(), now.UnixMilli(), now.UnixMilli(), now.UnixMilli(), now.UnixMilli()))
	msgs, ok := receiver.NormalizeMessages(body)
	if !ok || len(msgs) != 2 || msgs[0].Channel != inbound.ChannelInstagram || msgs[0].Body != "hello" || msgs[0].FromAddress != "ig:98765" || msgs[0].ThreadKey != "ig:98765" || !msgs[0].OccurredAt.Equal(now) || msgs[1].Attachments != 1 || msgs[1].Body != "" || msgs[0].Check() != nil || msgs[1].Check() != nil {
		t.Fatalf("messages: %+v", msgs)
	}
	if got, ok := receiver.NormalizeMessages([]byte(`{"object":"unknown"}`)); ok || len(got) != 0 {
		t.Fatal("unknown object accepted")
	}
	if err := checkSettings(meta{}, map[string]string{"graph_version": MetaGraphVersion}); err == nil {
		t.Fatal("missing channel accepted")
	}
	if err := checkSettings(meta{}, map[string]string{"graph_version": MetaGraphVersion, "instagram_account_id": "12345"}); err != nil {
		t.Fatal(err)
	}
}
