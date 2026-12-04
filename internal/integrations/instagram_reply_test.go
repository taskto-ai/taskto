package integrations

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/inbound"
	"taskto.ai/taskto/internal/msgsend"
	"taskto.ai/taskto/internal/serverkey"
)

const instagramRecipientID = "17841405793187218"

func instagramCreds() Credentials {
	return Credentials{Provider: "meta", Settings: map[string]string{"instagram_account_id": "67890", "graph_version": MetaGraphVersion}, Extra: map[string]Secret{"access_token": Secret(strings.Repeat("i", 50))}}
}

func instagramRequest() msgsend.Request {
	return msgsend.Request{Channel: inbound.ChannelInstagram, To: "ig:" + instagramRecipientID, Text: "hello"}
}

type captureTransport struct {
	status   int
	response string
	requests []*http.Request
	bodies   [][]byte
}

func (c *captureTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	raw, _ := io.ReadAll(r.Body)
	c.requests = append(c.requests, r)
	c.bodies = append(c.bodies, raw)
	return &http.Response{StatusCode: c.status, Body: io.NopCloser(strings.NewReader(c.response)), Header: http.Header{}, Request: r}, nil
}

func TestAnInstagramReplyGoesToTheInstagramHostOnTheConfiguredAccountWithTheExactBody(t *testing.T) {
	creds := instagramCreds()
	transport := &captureTransport{status: http.StatusOK, response: `{"recipient_id":"` + instagramRecipientID + `","message_id":"mid.1"}`}
	client := NewClient(meta{}, creds.Settings, egress.Policy{})
	client.http = &http.Client{Transport: transport}
	sent, err := sendMeta(context.Background(), client, creds, instagramRequest())
	if err != nil || sent.ProviderID != "mid.1" || len(transport.requests) != 1 {
		t.Fatalf("send: %+v %v, %d requests", sent, err, len(transport.requests))
	}
	r := transport.requests[0]
	if r.Method != http.MethodPost || r.URL.Scheme != "https" || r.URL.Host != "graph.instagram.com" || r.URL.Path != "/"+MetaGraphVersion+"/67890/messages" || r.URL.RawQuery != "" {
		t.Fatalf("request: %s %s", r.Method, r.URL)
	}
	if r.Header.Get("Authorization") != "Bearer "+strings.Repeat("i", 50) || r.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("headers: %v", r.Header)
	}
	if got, want := string(transport.bodies[0]), `{"message":{"text":"hello"},"recipient":{"id":"`+instagramRecipientID+`"}}`; got != want {
		t.Fatalf("body %s, want %s", got, want)
	}
}

func TestTheInstagramHostIsOwnedOnlyByAnIntegrationWithAnInstagramAccount(t *testing.T) {
	both := map[string]string{"instagram_account_id": "67890", "whatsapp_phone_number_id": "12345"}
	for _, tc := range []struct {
		name     string
		settings map[string]string
		hosts    []string
	}{
		{"instagram only", map[string]string{"instagram_account_id": "67890"}, []string{"graph.instagram.com"}},
		{"both", both, []string{"graph.facebook.com", "graph.instagram.com"}},
		{"whatsapp only", map[string]string{"whatsapp_phone_number_id": "12345"}, []string{"graph.facebook.com"}},
	} {
		if got := (meta{}).Hosts(tc.settings); !slices.Equal(got, tc.hosts) {
			t.Errorf("%s: hosts %v", tc.name, got)
		}
	}
	for _, tc := range []struct {
		name, host string
		settings   map[string]string
		owned      bool
	}{
		{"both, instagram", "graph.instagram.com", both, true},
		{"both, facebook", "graph.facebook.com", both, true},
		{"whatsapp only, instagram", "graph.instagram.com", map[string]string{"whatsapp_phone_number_id": "12345"}, false},
		{"instagram only, facebook", "graph.facebook.com", map[string]string{"instagram_account_id": "67890"}, false},
	} {
		client := NewClient(meta{}, tc.settings, egress.Policy{})
		_, err := client.NewRequest(context.Background(), http.MethodPost, "https://"+tc.host+"/"+MetaGraphVersion+"/67890/messages", nil)
		if tc.owned != (err == nil) || err != nil && !errors.Is(err, ErrHostNotOwned) {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
}

func TestAnInstagramReplyIsRefusedBeforeAnyRequestWhenTheIntegrationCannotSendIt(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		_, _ = w.Write([]byte(`{"recipient_id":"` + instagramRecipientID + `","message_id":"mid.1"}`))
	}))
	defer server.Close()
	client := NewClient(meta{}, nil, egress.Policy{}, WithTestEndpoint(strings.TrimPrefix(server.URL, "http://")))
	for _, tc := range []struct {
		name   string
		mutate func(*Credentials)
		code   apierr.Code
		unsent bool
	}{
		{"no token", func(c *Credentials) { c.Extra = nil }, apierr.CodeIntegrationUnavailable, true},
		{"another provider", func(c *Credentials) { c.Provider = "stripe" }, apierr.CodeIntegrationUnavailable, true},
		{"another graph version", func(c *Credentials) { c.Settings["graph_version"] = "v1.0" }, apierr.CodeIntegrationUnavailable, true},
		{"no account", func(c *Credentials) { delete(c.Settings, "instagram_account_id") }, apierr.CodeIntegrationInstagramReply, true},
		{"bad account", func(c *Credentials) { c.Settings["instagram_account_id"] = "67/890" }, apierr.CodeIntegrationInstagramReply, true},
		{"a WhatsApp number and no Instagram token", func(c *Credentials) { c.Settings["whatsapp_phone_number_id"] = "12345" }, apierr.CodeIntegrationInstagramReply, true},
	} {
		creds := instagramCreds()
		tc.mutate(&creds)
		_, err := sendMeta(context.Background(), client, creds, instagramRequest())
		var failure *msgsend.Error
		if !errors.As(err, &failure) || failure.Code != tc.code || !failure.Definite || failure.Unsent != tc.unsent {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
	if calls != 0 {
		t.Fatalf("%d requests left", calls)
	}
}

func TestAnInstagramReplyWithAnUnusableRecipientOrTextSendsNothing(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		_, _ = w.Write([]byte(`{"message_id":"mid.1"}`))
	}))
	defer server.Close()
	client := NewClient(meta{}, nil, egress.Policy{}, WithTestEndpoint(strings.TrimPrefix(server.URL, "http://")))
	creds := instagramCreds()
	for _, to := range []string{"", "ig:", "ig:1234", "ig:12a45", "ig:" + strings.Repeat("1", 31), "+15551234567", "bsuid:12345", "user@example.com", instagramRecipientID, "IG:" + instagramRecipientID} {
		req := instagramRequest()
		req.To = to
		if _, err := sendMeta(context.Background(), client, creds, req); err == nil {
			t.Errorf("address %q accepted", to)
		}
	}
	for name, text := range map[string]string{"empty": "", "not utf-8": "\xff\xfe", "1001 bytes": strings.Repeat("a", 1001), "1200 bytes in 600 characters": strings.Repeat("é", 600)} {
		req := instagramRequest()
		req.Text = text
		_, err := sendMeta(context.Background(), client, creds, req)
		var failure *msgsend.Error
		if !errors.As(err, &failure) || failure.Code != apierr.CodeIntegrationMessageRefused || !failure.Definite {
			t.Errorf("%s: %v", name, err)
		}
	}
	if calls != 0 {
		t.Fatalf("%d requests left", calls)
	}
	req := instagramRequest()
	req.Text = strings.Repeat("a", 1000)
	if _, err := sendMeta(context.Background(), client, creds, req); err != nil || calls != 1 {
		t.Fatalf("1000 bytes: %v, %d requests", err, calls)
	}
}

func TestWhatMetaAnswersToAnInstagramReplyDecidesWhetherItIsSentRefusedOrUnknown(t *testing.T) {
	long := strings.Repeat("m", 256)
	for _, tc := range []struct {
		name     string
		status   int
		body     string
		code     apierr.Code
		definite bool
	}{
		{"sent", 200, `{"recipient_id":"` + instagramRecipientID + `","message_id":"mid.1"}`, "", false},
		{"sent without a recipient echo", 200, `{"message_id":"mid.1"}`, "", false},
		{"no message id", 200, `{"recipient_id":"` + instagramRecipientID + `"}`, apierr.CodeIntegrationOutcomeUnknown, false},
		{"empty answer", 200, `{}`, apierr.CodeIntegrationOutcomeUnknown, false},
		{"another recipient", 200, `{"recipient_id":"99999","message_id":"mid.1"}`, apierr.CodeIntegrationOutcomeUnknown, false},
		{"an empty recipient echo", 200, `{"recipient_id":"","message_id":"mid.1"}`, apierr.CodeIntegrationOutcomeUnknown, false},
		{"a recipient echo that is null", 200, `{"recipient_id":null,"message_id":"mid.1"}`, apierr.CodeIntegrationOutcomeUnknown, false},
		{"a recipient echo that is a number", 200, `{"recipient_id":17841405793187218,"message_id":"mid.1"}`, apierr.CodeIntegrationOutcomeUnknown, false},
		{"a recipient echo given twice, the same value", 200, `{"recipient_id":"` + instagramRecipientID + `","recipient_id":"` + instagramRecipientID + `","message_id":"mid.1"}`, apierr.CodeIntegrationOutcomeUnknown, false},
		{"a recipient echo given twice, a number then the recipient", 200, `{"recipient_id":17841405793187218,"recipient_id":"` + instagramRecipientID + `","message_id":"mid.1"}`, apierr.CodeIntegrationOutcomeUnknown, false},
		{"a recipient echo given twice, an array then the recipient", 200, `{"recipient_id":["x"],"recipient_id":"` + instagramRecipientID + `","message_id":"mid.1"}`, apierr.CodeIntegrationOutcomeUnknown, false},
		{"a recipient echo given twice, null then the recipient", 200, `{"recipient_id":null,"recipient_id":"` + instagramRecipientID + `","message_id":"mid.1"}`, apierr.CodeIntegrationOutcomeUnknown, false},
		{"a recipient echo given twice, the recipient then a number", 200, `{"recipient_id":"` + instagramRecipientID + `","recipient_id":1,"message_id":"mid.1"}`, apierr.CodeIntegrationOutcomeUnknown, false},
		{"a recipient echo given twice, the recipient then another id", 200, `{"recipient_id":"` + instagramRecipientID + `","recipient_id":"99999","message_id":"mid.1"}`, apierr.CodeIntegrationOutcomeUnknown, false},
		{"a recipient echo given twice in another letter case, the same value", 200, `{"recipient_id":"` + instagramRecipientID + `","Recipient_Id":"` + instagramRecipientID + `","message_id":"mid.1"}`, apierr.CodeIntegrationOutcomeUnknown, false},
		{"a recipient echo given twice in another letter case, null then the recipient", 200, `{"recipient_id":null,"RECIPIENT_ID":"` + instagramRecipientID + `","message_id":"mid.1"}`, apierr.CodeIntegrationOutcomeUnknown, false},
		{"a recipient echo given twice in another letter case, a number then the recipient", 200, `{"RECIPIENT_ID":17841405793187218,"recipient_id":"` + instagramRecipientID + `","message_id":"mid.1"}`, apierr.CodeIntegrationOutcomeUnknown, false},
		{"a recipient echo given twice in another letter case, an array then the recipient", 200, `{"Recipient_ID":[1],"recipient_ID":"` + instagramRecipientID + `","message_id":"mid.1"}`, apierr.CodeIntegrationOutcomeUnknown, false},
		{"a recipient echo given twice with an escaped key", 200, `{"recipient_id":null,"recipient\u005fID":"` + instagramRecipientID + `","message_id":"mid.1"}`, apierr.CodeIntegrationOutcomeUnknown, false},
		{"a recipient echo given three times", 200, `{"recipient_id":"` + instagramRecipientID + `","recipient_id":"` + instagramRecipientID + `","RECIPIENT_ID":"` + instagramRecipientID + `","message_id":"mid.1"}`, apierr.CodeIntegrationOutcomeUnknown, false},
		{"a recipient echo given once after other members", 200, `{"message_id":"mid.1","other":{"recipient_id":1},"recipient_id":"` + instagramRecipientID + `"}`, "", false},
		{"an error and an id", 200, `{"message_id":"mid.1","error":{"code":1}}`, apierr.CodeIntegrationOutcomeUnknown, false},
		{"an id that is too long", 200, `{"message_id":"` + long + `"}`, apierr.CodeIntegrationOutcomeUnknown, false},
		{"not json", 200, `ok`, apierr.CodeIntegrationOutcomeUnknown, false},
		{"an id in a 202", 202, `{"message_id":"mid.1"}`, apierr.CodeIntegrationOutcomeUnknown, false},
		{"an id in a 400", 400, `{"message_id":"mid.1"}`, apierr.CodeIntegrationOutcomeUnknown, false},
		{"token refused", 400, `{"error":{"code":190}}`, apierr.CodeIntegrationCredentialsRefused, true},
		{"token refused with a subcode", 401, `{"error":{"code":190,"error_subcode":460}}`, apierr.CodeIntegrationCredentialsRefused, true},
		{"outside the window", 400, `{"error":{"code":10,"error_subcode":2534022}}`, apierr.CodeIntegrationMessageRefused, true},
		{"outside the window, other subcode", 400, `{"error":{"code":10,"error_subcode":2018278}}`, apierr.CodeIntegrationMessageRefused, true},
		{"no such Instagram user", 400, `{"error":{"code":100,"error_subcode":2534014}}`, apierr.CodeIntegrationMessageRefused, true},
		{"messages disabled by the account", 400, `{"error":{"code":200,"error_subcode":2534041}}`, apierr.CodeIntegrationMessageRefused, true},
		{"window code without its subcode", 400, `{"error":{"code":10}}`, apierr.CodeIntegrationOutcomeUnknown, false},
		{"window code with another subcode", 400, `{"error":{"code":10,"error_subcode":1}}`, apierr.CodeIntegrationOutcomeUnknown, false},
		{"a subcode under another code", 400, `{"error":{"code":100,"error_subcode":2534022}}`, apierr.CodeIntegrationOutcomeUnknown, false},
		{"the permission code with the window subcode", 400, `{"error":{"code":200,"error_subcode":2534022}}`, apierr.CodeIntegrationOutcomeUnknown, false},
		{"a refusal code in a 5xx", 500, `{"error":{"code":10,"error_subcode":2534022}}`, apierr.CodeIntegrationOutcomeUnknown, false},
		{"a token code in a 5xx", 503, `{"error":{"code":190}}`, apierr.CodeIntegrationOutcomeUnknown, false},
		{"a refusal that carries an id", 400, `{"message_id":"mid.1","error":{"code":10,"error_subcode":2534022}}`, apierr.CodeIntegrationOutcomeUnknown, false},
		{"a 4xx that is not json", 400, `bad`, apierr.CodeIntegrationOutcomeUnknown, false},
		{"a 4xx without an error", 400, `{}`, apierr.CodeIntegrationOutcomeUnknown, false},
		{"another error", 400, `{"error":{"code":1}}`, apierr.CodeIntegrationOutcomeUnknown, false},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(tc.status)
			_, _ = w.Write([]byte(tc.body))
		}))
		client := NewClient(meta{}, nil, egress.Policy{}, WithTestEndpoint(strings.TrimPrefix(server.URL, "http://")))
		sent, err := sendMeta(context.Background(), client, instagramCreds(), instagramRequest())
		server.Close()
		if tc.code == "" {
			if err != nil || sent.ProviderID != "mid.1" {
				t.Errorf("%s: %+v %v", tc.name, sent, err)
			}
			continue
		}
		var failure *msgsend.Error
		if !errors.As(err, &failure) || failure.Code != tc.code || failure.Definite != tc.definite || failure.Unsent {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
}

func TestAnAnswerToAnInstagramReplyThatIsCutShortOrTooLargeIsUnknown(t *testing.T) {
	success := `{"recipient_id":"` + instagramRecipientID + `","message_id":"mid.1"}`
	for name, serve := range map[string]func(http.ResponseWriter){
		"cut short": func(w http.ResponseWriter) {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				return
			}
			_, _ = fmt.Fprintf(conn, "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: %d\r\n\r\n%s", len(success)+500, success)
			_ = conn.Close()
		},
		"too large": func(w http.ResponseWriter) {
			_, _ = w.Write([]byte(success + strings.Repeat(" ", 70000)))
		},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { serve(w) }))
		client := NewClient(meta{}, nil, egress.Policy{}, WithTestEndpoint(strings.TrimPrefix(server.URL, "http://")))
		sent, err := sendMeta(context.Background(), client, instagramCreds(), instagramRequest())
		server.Close()
		var failure *msgsend.Error
		if !errors.As(err, &failure) || failure.Code != apierr.CodeIntegrationOutcomeUnknown || failure.Unsent || failure.Definite || sent.ProviderID != "" {
			t.Errorf("%s: %+v %v", name, sent, err)
		}
	}
}

func TestAnInstagramReplyWhoseAnswerIsLostIsUnknown(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err == nil {
			_ = conn.Close()
		}
	}))
	defer server.Close()
	client := NewClient(meta{}, nil, egress.Policy{}, WithTestEndpoint(strings.TrimPrefix(server.URL, "http://")))
	_, err := sendMeta(context.Background(), client, instagramCreds(), instagramRequest())
	var failure *msgsend.Error
	if !errors.As(err, &failure) || failure.Code != apierr.CodeIntegrationOutcomeUnknown || failure.Definite || failure.Unsent {
		t.Fatalf("%v", err)
	}
}

func TestAnInstagramOnlyIntegrationRepliesOnInstagramAndOneWithAWhatsAppNumberDoesNot(t *testing.T) {
	instagramOnly := newReplyRig(t, map[string]string{"instagram_account_id": "67890"})
	got, err := instagramOnly.svc.ReplyChannels(context.Background(), instagramOnly.ws, instagramOnly.in.ID, instagramOnly.space)
	if err != nil || !slices.Equal(got, []string{inbound.ChannelInstagram}) {
		t.Fatalf("instagram only: %v %v", got, err)
	}
	both := newReplyRig(t, map[string]string{"whatsapp_phone_number_id": "12345", "instagram_account_id": "67890"})
	got, err = both.svc.ReplyChannels(context.Background(), both.ws, both.in.ID, both.space)
	if err != nil || !slices.Equal(got, []string{inbound.ChannelWhatsApp}) {
		t.Fatalf("both: %v %v", got, err)
	}
}

func TestAnInstagramReplyIsSentOnceToTheAccountItCameFromAndStampsTheRecord(t *testing.T) {
	r := newReplyRig(t, map[string]string{"instagram_account_id": "67890"})
	record := r.instagram("ig.in")
	expect(t, r.reply(record, "thanks, on our way"), http.StatusOK)
	r.settled("done")
	calls := r.graph.requests()
	if len(calls) != 1 {
		t.Fatalf("%d requests", len(calls))
	}
	c := calls[0]
	recipient, _ := c.body["recipient"].(map[string]any)
	message, _ := c.body["message"].(map[string]any)
	if c.path != "/"+MetaGraphVersion+"/67890/messages" || c.authorization != "Bearer "+strings.Repeat("a", 50) || recipient["id"] != "55555" || message["text"] != "thanks, on our way" || len(c.body) != 2 {
		t.Fatalf("request: %+v", c)
	}
	var sent string
	var history int
	if err := r.db.QueryRow(`SELECT json_extract(data, '$.sent') FROM app_rows WHERE id = ?`, record).Scan(&sent); err != nil || sent == "" {
		t.Fatalf("sent: %q %v", sent, err)
	}
	if err := r.db.QueryRow(`SELECT count(*) FROM app_row_history WHERE row_id = ? AND action = 'message.sent' AND actor_system = ?`, record, fmt.Sprintf("integration:%d", r.in.ID)).Scan(&history); err != nil || history != 1 {
		t.Fatalf("history %d: %v", history, err)
	}
	if r.ledger() != "sent" {
		t.Fatalf("ledger %q", r.ledger())
	}
	var audited int
	if err := r.db.QueryRow(`SELECT count(*) FROM audit_events WHERE details LIKE ? OR details LIKE ? OR details LIKE ?`, "%thanks, on our way%", "%55555%", "%"+strings.Repeat("a", 50)+"%").Scan(&audited); err != nil || audited != 0 {
		t.Fatalf("the reply reached the audit log: %d %v", audited, err)
	}
	for _, secret := range []string{"thanks, on our way", "55555", strings.Repeat("a", 50)} {
		if strings.Contains(r.logs.String(), secret) {
			t.Fatalf("%q reached the log", secret)
		}
	}
}

func TestAnInstagramReplyToARecordWhoseAddressWasEditedSendsNothing(t *testing.T) {
	r := newReplyRig(t, map[string]string{"instagram_account_id": "67890"})
	record := r.instagram("ig.in")
	if _, err := r.db.Exec(`UPDATE app_rows SET data = json_set(data, '$.sender', 'ig:99999') WHERE id = ?`, record); err != nil {
		t.Fatal(err)
	}
	expect(t, r.reply(record, "hello"), http.StatusOK)
	e := r.settled("failed")
	if e.code != string(apierr.CodeIntegrationMessageRefused) || len(r.graph.requests()) != 0 {
		t.Fatalf("entry %+v, %d requests", e, len(r.graph.requests()))
	}
}

func TestAnInstagramReplyWhoseAnswerWasLostIsNeverSentAgain(t *testing.T) {
	r := newReplyRig(t, map[string]string{"instagram_account_id": "67890"})
	record := r.instagram("ig.in")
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
	if err := r.db.QueryRow(`SELECT json_extract(data, '$.sent') FROM app_rows WHERE id = ?`, record).Scan(&sent); err != nil || sent != nil {
		t.Fatalf("an unknown outcome stamped the record: %v %v", sent, err)
	}
}

func TestADefiniteRefusalByInstagramFailsTheEntryAndIsNotRepeated(t *testing.T) {
	for _, tc := range []struct{ mode, code string }{
		{"igclosed", string(apierr.CodeIntegrationMessageRefused)},
		{"token", string(apierr.CodeIntegrationCredentialsRefused)},
	} {
		r := newReplyRig(t, map[string]string{"instagram_account_id": "67890"})
		record := r.instagram("ig.in")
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

func TestAnInstagramReplyIsNotSentWhenTheIntegrationLostTheSpaceOrIsAnotherWorkspaces(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		_, _ = w.Write([]byte(`{"message_id":"mid.1"}`))
	}))
	defer server.Close()
	policy := egress.MustParse("127.0.0.1")
	e := newEnvWith(t, Options{PublicURL: hookOrigin, Egress: &policy, ClientOptions: []ClientOption{WithTestEndpoint(strings.TrimPrefix(server.URL, "http://"))}})
	owner, workspace := e.setup()
	space := e.privateSpace(owner, workspace)
	in := e.create(owner, workspace, map[string]any{"provider": "meta", "name": "instagram", "settings": map[string]string{"instagram_account_id": "67890", "graph_version": MetaGraphVersion}, "secrets": map[string]string{"access_token": strings.Repeat("a", 50), "webhook_secret": strings.Repeat("a", 32)}})
	req := msgsend.Request{WorkspaceID: workspace, IntegrationID: in.ID, SpaceID: space, Channel: inbound.ChannelInstagram, To: "ig:55555", Text: "hello"}
	if _, err := e.svc.SendMessage(context.Background(), req); err == nil {
		t.Fatal("unallowed space accepted")
	}
	if _, err := e.db.Exec(`INSERT INTO integration_spaces (integration_id, space_id) VALUES (?, ?)`, in.ID, space); err != nil {
		t.Fatal(err)
	}
	req.WorkspaceID++
	if _, err := e.svc.SendMessage(context.Background(), req); err == nil {
		t.Fatal("wrong workspace accepted")
	}
	if calls != 0 {
		t.Fatalf("provider received %d calls", calls)
	}
	req.WorkspaceID = workspace
	if sent, err := e.svc.SendMessage(context.Background(), req); err != nil || sent.ProviderID != "mid.1" || calls != 1 {
		t.Fatalf("%+v %v, %d calls", sent, err, calls)
	}
}

func TestAWhatsAppNumberCannotBeAddedToAnInstagramIntegrationWithoutANewAccessToken(t *testing.T) {
	e := newEnv(t, hookOrigin)
	owner, workspace := e.setup()
	in := e.create(owner, workspace, map[string]any{"provider": "meta", "name": "instagram", "settings": map[string]string{"instagram_account_id": "67890", "graph_version": MetaGraphVersion}, "secrets": map[string]string{"access_token": strings.Repeat("a", 50), "webhook_secret": strings.Repeat("a", 32)}})
	path := wsPath(workspace, fmt.Sprintf("integrations/%d", in.ID))
	settings := map[string]string{"instagram_account_id": "67890", "whatsapp_phone_number_id": "12345", "graph_version": MetaGraphVersion}
	expectCode(t, owner.do(http.MethodPatch, path, map[string]any{"settings": settings}), http.StatusBadRequest, string(apierr.CodeIntegrationSecretRequired))
	expectCode(t, owner.do(http.MethodPatch, path, map[string]any{"settings": settings, "secrets": map[string]string{"access_token": strings.Repeat("a", 50)}}), http.StatusBadRequest, string(apierr.CodeIntegrationSecretRequired))
	expect(t, owner.do(http.MethodPatch, path, map[string]any{"settings": settings, "secrets": map[string]string{"access_token": strings.Repeat("b", 50)}}), http.StatusOK)
}

func TestAWhatsAppNumberCannotBeAddedWithTheStoredAccessTokenWhileAnotherSecretIsUnreadable(t *testing.T) {
	e := newEnv(t, hookOrigin)
	owner, workspace := e.setup()
	token := strings.Repeat("a", 50)
	in := e.create(owner, workspace, map[string]any{"provider": "meta", "name": "instagram", "settings": map[string]string{"instagram_account_id": "67890", "graph_version": MetaGraphVersion}, "secrets": map[string]string{"access_token": token, "webhook_secret": strings.Repeat("a", 32)}})
	other, err := serverkey.Load(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e.store.key = other
	path := wsPath(workspace, fmt.Sprintf("integrations/%d", in.ID))
	expect(t, owner.do(http.MethodPatch, path, map[string]any{"secrets": map[string]string{"access_token": token}}), http.StatusOK)
	settings := map[string]string{"instagram_account_id": "67890", "whatsapp_phone_number_id": "12345", "graph_version": MetaGraphVersion}
	expectCode(t, owner.do(http.MethodPatch, path, map[string]any{"settings": settings, "secrets": map[string]string{"access_token": token, "webhook_secret": strings.Repeat("c", 32)}}), http.StatusBadRequest, string(apierr.CodeIntegrationSecretRequired))
	expect(t, owner.do(http.MethodPatch, path, map[string]any{"settings": settings, "secrets": map[string]string{"access_token": strings.Repeat("b", 50), "webhook_secret": strings.Repeat("c", 32)}}), http.StatusOK)
}

func TestTheInstagramAccountOfAnIntegrationCannotBeChangedOrCleared(t *testing.T) {
	e := newEnv(t, hookOrigin)
	owner, workspace := e.setup()
	in := e.create(owner, workspace, map[string]any{"provider": "meta", "name": "instagram", "settings": map[string]string{"instagram_account_id": "67890", "graph_version": MetaGraphVersion}, "secrets": map[string]string{"access_token": strings.Repeat("a", 50), "webhook_secret": strings.Repeat("a", 32)}})
	path := wsPath(workspace, fmt.Sprintf("integrations/%d", in.ID))
	for _, settings := range []map[string]string{
		{"instagram_account_id": "99999", "graph_version": MetaGraphVersion},
		{"whatsapp_phone_number_id": "12345", "graph_version": MetaGraphVersion},
	} {
		expectCode(t, owner.do(http.MethodPatch, path, map[string]any{"settings": settings, "secrets": map[string]string{"access_token": strings.Repeat("b", 50)}}), http.StatusBadRequest, string(apierr.CodeIntegrationSettingInvalid))
	}
}
