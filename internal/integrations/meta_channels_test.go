package integrations

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/apps"
	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/inbound"
	"taskto.ai/taskto/internal/msgsend"
)

type recordedCall struct {
	host, path, authorization, body string
	headers                         http.Header
}

type hostTransport struct {
	mu    sync.Mutex
	calls []recordedCall
}

func (h *hostTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	raw, _ := io.ReadAll(r.Body)
	h.mu.Lock()
	h.calls = append(h.calls, recordedCall{host: r.URL.Host, path: r.URL.String(), authorization: r.Header.Get("Authorization"), body: string(raw), headers: r.Header.Clone()})
	h.mu.Unlock()
	answer := `{"messages":[{"id":"wamid.1"}]}`
	if r.URL.Host == instagramHost {
		answer = `{"message_id":"mid.1"}`
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(answer)), Header: http.Header{}, Request: r}, nil
}

func combinedCreds() Credentials {
	return Credentials{Provider: "meta", Settings: withVersion(bothSettings),
		Extra: map[string]Secret{"access_token": Secret(tok("w")), secretInstagramAccessToken: Secret(tok("i"))}}
}

func stubbedClient(creds Credentials, transport http.RoundTripper) *Client {
	client := NewClient(meta{}, creds.Settings, egress.Policy{})
	client.http = &http.Client{Transport: transport}
	return client
}

func whatsappRequest() msgsend.Request {
	return msgsend.Request{Channel: inbound.ChannelWhatsApp, To: "+15551234567", Text: "hello"}
}

func TestACombinedIntegrationSendsEachChannelToItsOwnHostWithOnlyItsOwnToken(t *testing.T) {
	creds := combinedCreds()
	transport := &hostTransport{}
	client := stubbedClient(creds, transport)
	if _, err := sendMeta(context.Background(), client, creds, whatsappRequest()); err != nil {
		t.Fatal(err)
	}
	if _, err := sendMeta(context.Background(), client, creds, instagramRequest()); err != nil {
		t.Fatal(err)
	}
	if len(transport.calls) != 2 {
		t.Fatalf("%d requests", len(transport.calls))
	}
	for _, tc := range []struct {
		call       recordedCall
		host, path string
		own, other string
	}{
		{transport.calls[0], "graph.facebook.com", "/" + MetaGraphVersion + "/12345/messages", tok("w"), tok("i")},
		{transport.calls[1], "graph.instagram.com", "/" + MetaGraphVersion + "/67890/messages", tok("i"), tok("w")},
	} {
		if tc.call.host != tc.host || tc.call.path != "https://"+tc.host+tc.path || tc.call.authorization != "Bearer "+tc.own {
			t.Errorf("%s: %+v", tc.host, tc.call)
		}
		everything := tc.call.path + tc.call.body + fmt.Sprint(tc.call.headers)
		if strings.Contains(everything, tc.other) {
			t.Errorf("%s: the other channel's token is in the request", tc.host)
		}
	}
}

func TestEachChannelsClientOwnsOnlyItsOwnHostAndKeepsTheEgressClient(t *testing.T) {
	creds := combinedCreds()
	broad := stubbedClient(creds, &hostTransport{})
	for _, tc := range []struct {
		channel, own, other string
	}{
		{inbound.ChannelWhatsApp, "graph.facebook.com", "graph.instagram.com"},
		{inbound.ChannelInstagram, "graph.instagram.com", "graph.facebook.com"},
	} {
		transport := &hostTransport{}
		broad.http = &http.Client{Transport: transport}
		narrow, host := broad.forMetaChannel(tc.channel)
		if host != tc.own || narrow.http != broad.http {
			t.Fatalf("%s: host %q, same egress client %v", tc.channel, host, narrow.http == broad.http)
		}
		if _, err := narrow.NewRequest(context.Background(), http.MethodPost, "https://"+tc.own+"/v/1/messages", nil); err != nil {
			t.Errorf("%s: own host: %v", tc.channel, err)
		}
		if _, err := narrow.NewRequest(context.Background(), http.MethodPost, "https://"+tc.other+"/v/1/messages", nil); !errors.Is(err, ErrHostNotOwned) {
			t.Errorf("%s: other host: %v", tc.channel, err)
		}
		built, err := broad.NewRequest(context.Background(), http.MethodPost, "https://"+tc.other+"/v/1/messages", nil)
		if err != nil {
			t.Fatal(err)
		}
		response, err := narrow.Do(built)
		if response != nil {
			_ = response.Body.Close()
		}
		if !errors.Is(err, ErrHostNotOwned) || len(transport.calls) != 0 {
			t.Errorf("%s: a request for the other host reached the transport: %v, %d calls", tc.channel, err, len(transport.calls))
		}
	}
}

func TestAnInstagramReplyOnACombinedIntegrationWithoutItsTokenIsRefusedUnsentWhileWhatsAppStillGoes(t *testing.T) {
	creds := combinedCreds()
	delete(creds.Extra, secretInstagramAccessToken)
	transport := &hostTransport{}
	client := stubbedClient(creds, transport)
	_, err := sendMeta(context.Background(), client, creds, instagramRequest())
	var failure *msgsend.Error
	if !errors.As(err, &failure) || failure.Code != apierr.CodeIntegrationInstagramReply || !failure.Definite || !failure.Unsent || len(transport.calls) != 0 {
		t.Fatalf("%v, %d requests", err, len(transport.calls))
	}
	if _, err := sendMeta(context.Background(), client, creds, whatsappRequest()); err != nil || len(transport.calls) != 1 || transport.calls[0].authorization != "Bearer "+tok("w") {
		t.Fatalf("whatsapp: %v, %d requests", err, len(transport.calls))
	}
}

func TestAnInstagramOnlyIntegrationStillSendsWithItsAccessTokenAndIgnoresAnotherName(t *testing.T) {
	creds := instagramCreds()
	creds.Extra[secretInstagramAccessToken] = Secret(tok("z"))
	transport := &hostTransport{}
	if _, err := sendMeta(context.Background(), stubbedClient(creds, transport), creds, instagramRequest()); err != nil || len(transport.calls) != 1 ||
		transport.calls[0].authorization != "Bearer "+strings.Repeat("i", 50) || transport.calls[0].host != instagramHost {
		t.Fatalf("%v, %+v", err, transport.calls)
	}
}

func bothTokens() map[string]string {
	return map[string]string{secretInstagramAccessToken: tok("i")}
}

func (r *replyRig) setTokens(access, instagram string) {
	r.t.Helper()
	expect(r.t, r.owner.do(http.MethodPatch, wsPath(r.ws, fmt.Sprintf("integrations/%d", r.in.ID)), tokenBody(access, instagram)), http.StatusOK)
}

func (r *replyRig) channels() []string {
	r.t.Helper()
	channels, err := r.svc.ReplyChannels(context.Background(), r.ws, r.in.ID, r.space)
	if err != nil {
		r.t.Fatal(err)
	}
	return channels
}

func (r *replyRig) onlyCall() graphCall {
	r.t.Helper()
	calls := r.graph.requests()
	if len(calls) != 1 {
		r.t.Fatalf("%d requests", len(calls))
	}
	return calls[0]
}

func TestAReplyOnEachChannelOfACombinedIntegrationUsesThatChannelsAccountAndToken(t *testing.T) {
	r := newReplyRigWithSecrets(t, bothSettings, bothTokens())
	if got := strings.Join(r.channels(), ","); got != "whatsapp,instagram" {
		t.Fatalf("channels %q", got)
	}
	expect(t, r.reply(r.whatsApp("wamid.in", "15551234567", ""), "to whatsapp"), http.StatusOK)
	r.settled("done")
	expect(t, r.reply(r.instagram("ig.in"), "to instagram"), http.StatusOK)
	r.settled("done")
	calls := r.graph.requests()
	if len(calls) != 2 || calls[0].path != "/"+MetaGraphVersion+"/12345/messages" || calls[0].authorization != "Bearer "+tok("a") ||
		calls[1].path != "/"+MetaGraphVersion+"/67890/messages" || calls[1].authorization != "Bearer "+tok("i") {
		t.Fatalf("calls %+v", calls)
	}
}

func TestAnInstagramReplyRefusedForWantOfItsTokenCanBeRetriedOnceTheTokenIsSet(t *testing.T) {
	r := newReplyRig(t, bothSettings)
	if got := strings.Join(r.channels(), ","); got != "whatsapp" {
		t.Fatalf("channels %q", got)
	}
	expect(t, r.reply(r.instagram("ig.in"), "hello"), http.StatusOK)
	e := r.settled("failed")
	if e.code != string(apierr.CodeIntegrationInstagramReply) || len(r.graph.requests()) != 0 || r.ledger() != "" {
		t.Fatalf("entry %+v, %d requests, ledger %q", e, len(r.graph.requests()), r.ledger())
	}
	r.setTokens("", tok("i"))
	if got := strings.Join(r.channels(), ","); got != "whatsapp,instagram" {
		t.Fatalf("channels after the token %q", got)
	}
	r.replay(e.id)
	r.settled("done")
	if call := r.onlyCall(); call.path != "/"+MetaGraphVersion+"/67890/messages" || call.authorization != "Bearer "+tok("i") || r.ledger() != "sent" {
		t.Fatalf("call %+v, ledger %q", call, r.ledger())
	}
}

func TestAQueuedInstagramReplyUsesTheTokenOfTheMomentItIsSent(t *testing.T) {
	r := newReplyRigWithSecrets(t, bothSettings, bothTokens())
	record := r.instagram("ig.in")
	r.beforeSend(func() {
		r.beforeSend(nil)
		r.setTokens("", tok("n"))
	})
	expect(t, r.reply(record, "hello"), http.StatusOK)
	r.settled("done")
	if call := r.onlyCall(); call.authorization != "Bearer "+tok("n") {
		t.Fatalf("authorization %q", call.authorization)
	}
}

func TestAnUnreadableInstagramTokenLeavesWhatsAppAndSignedMessagesWorking(t *testing.T) {
	r := newReplyRigWithSecrets(t, bothSettings, bothTokens())
	whatsapp := r.whatsApp("wamid.in", "15551234567", "")
	instagram := r.instagram("ig.in")
	if _, err := r.db.Exec(`UPDATE integration_secrets SET sealed = randomblob(48) WHERE integration_id = ? AND name = ?`, r.in.ID, secretInstagramAccessToken); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(r.channels(), ","); got != "whatsapp" {
		t.Fatalf("channels %q", got)
	}
	r.whatsApp("wamid.second", "15551234568", "")
	r.instagram("ig.second")
	expect(t, r.reply(instagram, "hello"), http.StatusOK)
	e := r.settled("failed")
	if e.code != string(apierr.CodeIntegrationInstagramReply) || len(r.graph.requests()) != 0 {
		t.Fatalf("entry %+v, %d requests", e, len(r.graph.requests()))
	}
	expect(t, r.reply(whatsapp, "hello"), http.StatusOK)
	r.settled("done")
	if call := r.onlyCall(); call.path != "/"+MetaGraphVersion+"/12345/messages" || call.authorization != "Bearer "+tok("a") {
		t.Fatalf("call %+v", call)
	}
	check := decode[CheckResult](t, r.owner.do(http.MethodPost, wsPath(r.ws, fmt.Sprintf("integrations/%d/check", r.in.ID)), nil))
	if check.OK || check.Code != apierr.CodeIntegrationSecretUnreadable || check.Params["secret"] != secretInstagramAccessToken {
		t.Fatalf("check %+v", check)
	}
}

func TestAProviderAnswerThatEchoesTheBearerIsNotKeptAnywhere(t *testing.T) {
	r := newReplyRigWithSecrets(t, bothSettings, bothTokens())
	record := r.instagram("ig.in")
	r.graph.setMode("echo")
	expect(t, r.reply(record, "hello"), http.StatusOK)
	e := r.settled("failed")
	if e.code != string(apierr.CodeIntegrationOutcomeUnknown) {
		t.Fatalf("entry %+v", e)
	}
	var kept int
	if err := r.db.QueryRow(`SELECT (SELECT count(*) FROM app_effects WHERE error_params LIKE ?) + (SELECT count(*) FROM audit_events WHERE details LIKE ?) + (SELECT count(*) FROM integration_sends WHERE provider_message_id LIKE ?)`, "%"+tok("i")+"%", "%"+tok("i")+"%", "%"+tok("i")+"%").Scan(&kept); err != nil || kept != 0 {
		t.Fatalf("the echoed token was kept: %d %v", kept, err)
	}
	if strings.Contains(r.logs.String(), tok("i")) {
		t.Fatal("the echoed token reached the log")
	}
}

func TestAProviderAnswerThatAcceptsTheMessageButEchoesTheBearerAsItsIdIsNotKeptAnywhere(t *testing.T) {
	for _, tc := range []struct {
		name   string
		record func(*replyRig) int64
		token  string
	}{
		{"instagram", func(r *replyRig) int64 { return r.instagram("ig.in") }, tok("i")},
		{"whatsapp", func(r *replyRig) int64 { return r.whatsApp("wamid.in", "15551234567", "") }, tok("a")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newReplyRigWithSecrets(t, bothSettings, bothTokens())
			record := tc.record(r)
			r.graph.setMode("echoid")
			expect(t, r.reply(record, "hello"), http.StatusOK)
			e := r.settled("failed")
			if e.code != string(apierr.CodeIntegrationOutcomeUnknown) || len(r.graph.requests()) != 1 {
				t.Fatalf("entry %+v, %d requests", e, len(r.graph.requests()))
			}
			var kept int
			like := "%" + tc.token + "%"
			if err := r.db.QueryRow(`SELECT (SELECT count(*) FROM app_effects WHERE error_params LIKE ?) + (SELECT count(*) FROM audit_events WHERE details LIKE ?) + (SELECT count(*) FROM integration_sends WHERE provider_message_id LIKE ?)`, like, like, like).Scan(&kept); err != nil || kept != 0 {
				t.Fatalf("the echoed token was kept: %d %v", kept, err)
			}
			if strings.Contains(r.logs.String(), tc.token) {
				t.Fatal("the echoed token reached the log")
			}
			r.replay(e.id)
			r.settled("failed")
			if len(r.graph.requests()) != 1 {
				t.Fatalf("the reply was sent again: %d requests", len(r.graph.requests()))
			}
		})
	}
}

const textChannelApp = `{
  "components": [{"id":"root","component":"Text","text":"Inbox"}],
  "collection": {"fields": [
    {"name": "channel", "type": "string", "max_length": 20, "required": true},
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

func TestAReleaseWithATextChannelFieldKeepsRepliesOnWhatsAppWhenTheIntegrationGainsInstagram(t *testing.T) {
	r := newReplyRig(t, bothSettings)
	r.appJSON = textChannelApp
	r.app, r.approval = r.publish("Legacy")
	whatsapp := r.whatsApp("wamid.in", "15551234567", "")
	instagram := r.instagram("ig.in")
	r.setTokens("", tok("i"))
	if got := strings.Join(r.channels(), ","); got != "whatsapp,instagram" {
		t.Fatalf("channels %q", got)
	}
	expect(t, r.reply(instagram, "hello"), http.StatusOK)
	e := r.settled("failed")
	if e.code != string(apierr.CodeIntegrationMessageRefused) || len(r.graph.requests()) != 0 || r.ledger() != "" {
		t.Fatalf("entry %+v, %d requests, ledger %q", e, len(r.graph.requests()), r.ledger())
	}
	expect(t, r.reply(whatsapp, "hello"), http.StatusOK)
	r.settled("done")
	if call := r.onlyCall(); call.path != "/"+MetaGraphVersion+"/12345/messages" || call.authorization != "Bearer "+tok("a") {
		t.Fatalf("call %+v", call)
	}
}

const whatsappChoiceApp = `{
  "components": [{"id":"root","component":"Text","text":"Inbox"}],
  "collection": {"fields": [
    {"name": "channel", "type": "choice", "options": ["whatsapp"], "required": true},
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

func TestAnAppThatNamesOnlyWhatsAppCannotBePublishedOnAnIntegrationThatRepliesOnBothChannels(t *testing.T) {
	r := newReplyRigWithSecrets(t, bothSettings, bothTokens())
	r.appJSON = whatsappChoiceApp
	app := r.draft("Narrow")
	hash := decode[apps.IntegrationStatus](t, r.owner.do(http.MethodGet, r.appsPath(fmt.Sprintf("/%d/integrations", app.ID)), nil)).Slots[0].ContractHash
	rec := r.owner.do(http.MethodPost, r.appsPath(fmt.Sprintf("/%d/integrations/inbox/request", app.ID)), map[string]any{"contract_hash": hash})
	expect(t, rec, http.StatusOK)
	approval := decode[apps.IntegrationApproval](t, rec)
	expect(t, r.owner.do(http.MethodPost, wsPath(r.ws, fmt.Sprintf("integration-approvals/%d/approve", approval.ID)), map[string]any{"integration_id": r.in.ID}), http.StatusOK)
	expectCode(t, r.owner.do(http.MethodPost, r.appsPath(fmt.Sprintf("/%d/publish", app.ID)), map[string]any{"version": app.Version, "acknowledge": []any{}}), http.StatusConflict, string(apierr.CodeAppReplyChannel))
}

func TestAnInstagramTokenSetWhileAReplyWaitsDoesNotLetALegacyReleaseSendOnInstagram(t *testing.T) {
	r := newReplyRig(t, bothSettings)
	r.appJSON = textChannelApp
	r.app, r.approval = r.publish("Legacy")
	instagram := r.instagram("ig.in")
	r.beforeSend(func() {
		r.beforeSend(nil)
		r.setTokens("", tok("i"))
	})
	expect(t, r.reply(instagram, "hello"), http.StatusOK)
	e := r.settled("failed")
	if e.code != string(apierr.CodeIntegrationMessageRefused) || len(r.graph.requests()) != 0 || r.ledger() != "" {
		t.Fatalf("entry %+v, %d requests, ledger %q", e, len(r.graph.requests()), r.ledger())
	}
}

func TestAWhatsAppNumberAddedWhileAnInstagramReplyWaitsDoesNotLetALegacyReleaseSendOnInstagram(t *testing.T) {
	r := newReplyRig(t, map[string]string{"instagram_account_id": "67890"})
	r.appJSON = textChannelApp
	r.app, r.approval = r.publish("Legacy")
	if got := strings.Join(r.channels(), ","); got != "instagram" {
		t.Fatalf("channels %q", got)
	}
	instagram := r.instagram("ig.in")
	r.beforeSend(func() {
		r.beforeSend(nil)
		body := tokenBody(tok("w"), strings.Repeat("a", 50))
		body["settings"] = withVersion(bothSettings)
		expect(t, r.owner.do(http.MethodPatch, wsPath(r.ws, fmt.Sprintf("integrations/%d", r.in.ID)), body), http.StatusOK)
	})
	expect(t, r.reply(instagram, "hello"), http.StatusOK)
	e := r.settled("failed")
	if e.code != string(apierr.CodeIntegrationMessageRefused) || len(r.graph.requests()) != 0 || r.ledger() != "" {
		t.Fatalf("entry %+v, %d requests, ledger %q", e, len(r.graph.requests()), r.ledger())
	}
}

func TestAChannelThatIsNotTheFirstTheIntegrationRepliesOnIsRefusedUnsentForATextFieldBeforeAnyRequest(t *testing.T) {
	withoutWhatsAppToken := combinedCreds()
	delete(withoutWhatsAppToken.Extra, "access_token")
	for _, tc := range []struct {
		name  string
		creds Credentials
		req   msgsend.Request
	}{
		{"instagram after whatsapp", combinedCreds(), instagramRequest()},
		{"whatsapp that is not sendable", withoutWhatsAppToken, whatsappRequest()},
	} {
		transport := &hostTransport{}
		tc.req.FirstChannelOnly = true
		_, err := sendMeta(context.Background(), stubbedClient(tc.creds, transport), tc.creds, tc.req)
		var failure *msgsend.Error
		if !errors.As(err, &failure) || failure.Code != apierr.CodeIntegrationMessageRefused || !failure.Definite || !failure.Unsent || len(transport.calls) != 0 {
			t.Errorf("%s: %v, %d requests", tc.name, err, len(transport.calls))
		}
		tc.req.FirstChannelOnly = false
		if _, err := sendMeta(context.Background(), stubbedClient(tc.creds, transport), tc.creds, tc.req); err != nil || len(transport.calls) != 1 {
			t.Errorf("%s from a choice field: %v, %d requests", tc.name, err, len(transport.calls))
		}
	}
}
