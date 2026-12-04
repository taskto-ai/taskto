package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/inbound"
	"taskto.ai/taskto/internal/msgsend"
)

func TestMetaSendSynthetic(t *testing.T) {
	calls := 0
	status, response := http.StatusOK, `{"messages":[{"id":"wamid.synthetic"}]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method != http.MethodPost || r.URL.Path != "/"+MetaGraphVersion+"/12345/messages" || r.Header.Get("Authorization") != "Bearer credential" {
			t.Errorf("wrong request: %s %s", r.Method, r.URL.Path)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		if body["to"] != "15551234567" || hasRecipient(body) || body["messaging_product"] != "whatsapp" || body["type"] != "text" || body["recipient_type"] != "individual" || body["text"].(map[string]any)["body"] != "hello" {
			t.Errorf("wrong body: %#v", body)
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(response))
	}))
	defer server.Close()
	client := NewClient(meta{}, nil, egress.Policy{}, WithTestEndpoint(strings.TrimPrefix(server.URL, "http://")))
	creds := Credentials{Settings: map[string]string{"whatsapp_phone_number_id": "12345"}, Extra: map[string]Secret{"access_token": "credential"}}
	req := msgsend.Request{Channel: inbound.ChannelWhatsApp, To: "+15551234567", Text: "hello"}
	sent, err := sendMeta(context.Background(), client, creds, req)
	if err != nil || sent.ProviderID != "wamid.synthetic" {
		t.Fatalf("send: %+v %v", sent, err)
	}
	for _, tc := range []struct {
		status   int
		body     string
		code     apierr.Code
		definite bool
	}{
		{400, `{"error":{"code":190}}`, apierr.CodeIntegrationCredentialsRefused, true},
		{400, `{"error":{"code":131047}}`, apierr.CodeIntegrationMessageWindowClosed, true},
		{500, `{"error":{"code":131047}}`, apierr.CodeIntegrationOutcomeUnknown, false},
		{200, `{"error":{"code":131047}}`, apierr.CodeIntegrationOutcomeUnknown, false},
		{400, `{"error":{"code":131062}}`, apierr.CodeIntegrationOutcomeUnknown, false},
		{500, `{"error":{"code":1}}`, apierr.CodeIntegrationOutcomeUnknown, false},
		{200, `{}`, apierr.CodeIntegrationOutcomeUnknown, false},
	} {
		status, response = tc.status, tc.body
		_, err = sendMeta(context.Background(), client, creds, req)
		var failure *msgsend.Error
		if !errors.As(err, &failure) || failure.Code != tc.code || failure.Definite != tc.definite {
			t.Errorf("response %d %s: %v", tc.status, tc.body, err)
		}
	}
	before := calls
	for _, address := range []string{"bsuid:abc", "+123/456", "+0123", "15551234567", "+1234567890123456"} {
		req.To = address
		_, err = sendMeta(context.Background(), client, creds, req)
		var failure *msgsend.Error
		if !errors.As(err, &failure) || !failure.Definite {
			t.Errorf("address %q: %v", address, err)
		}
	}
	req.Channel, req.To = inbound.ChannelInstagram, "ig:12345"
	_, err = sendMeta(context.Background(), client, creds, req)
	if err == nil || calls != before {
		t.Fatalf("unsupported recipient reached provider: calls %d, err %v", calls-before, err)
	}
	server.Close()
	req.Channel, req.To = inbound.ChannelWhatsApp, "+15551234567"
	_, err = sendMeta(context.Background(), client, creds, req)
	var failure *msgsend.Error
	if !errors.As(err, &failure) || failure.Definite || failure.Code != apierr.CodeIntegrationOutcomeUnknown {
		t.Fatalf("transport failure: %v", err)
	}
}

func TestMetaSendRequiresWorkspaceAndSpace(t *testing.T) {
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		_, _ = w.Write([]byte(`{"messages":[{"id":"wamid.synthetic"}]}`))
	}))
	defer server.Close()
	policy := egress.MustParse("127.0.0.1")
	e := newEnvWith(t, Options{PublicURL: hookOrigin, Egress: &policy, ClientOptions: []ClientOption{WithTestEndpoint(strings.TrimPrefix(server.URL, "http://"))}})
	owner, workspace := e.setup()
	space := e.privateSpace(owner, workspace)
	in := e.create(owner, workspace, map[string]any{"provider": "meta", "name": "whatsapp", "settings": map[string]string{"whatsapp_phone_number_id": "12345", "graph_version": MetaGraphVersion}, "secrets": map[string]string{"access_token": strings.Repeat("a", 50), "webhook_secret": strings.Repeat("a", 32)}})
	req := msgsend.Request{WorkspaceID: workspace, IntegrationID: in.ID, SpaceID: space, Channel: inbound.ChannelWhatsApp, To: "+15551234567", Text: "hello"}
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
	req.WorkspaceID = workspace
	if _, err := e.svc.SendMessage(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("provider received %d calls", calls)
	}
}

func businessScopedFake(t *testing.T) (*Client, *[]map[string]any, *int, *string) {
	t.Helper()
	var bodies []map[string]any
	status := http.StatusOK
	response := `{"messages":[{"id":"wamid.synthetic"}]}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/"+MetaGraphVersion+"/12345/messages" || r.Header.Get("Authorization") != "Bearer credential" {
			t.Errorf("wrong request: %s %s", r.Method, r.URL.Path)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		bodies = append(bodies, body)
		w.WriteHeader(status)
		_, _ = w.Write([]byte(response))
	}))
	t.Cleanup(server.Close)
	return NewClient(meta{}, nil, egress.Policy{}, WithTestEndpoint(strings.TrimPrefix(server.URL, "http://"))), &bodies, &status, &response
}

func TestMetaSendToABusinessScopedIDUsesRecipientAndNoPhoneField(t *testing.T) {
	client, bodies, _, _ := businessScopedFake(t)
	creds := Credentials{Settings: map[string]string{"whatsapp_phone_number_id": "12345"}, Extra: map[string]Secret{"access_token": "credential"}}
	for _, id := range []string{"US.13491208655302741918", "BR.abc123", "US.ENT.11815799212886844830", "US." + strings.Repeat("a", 128)} {
		before := len(*bodies)
		sent, err := sendMeta(context.Background(), client, creds, msgsend.Request{Channel: inbound.ChannelWhatsApp, To: "bsuid:" + id, Text: "hello"})
		if err != nil || sent.ProviderID != "wamid.synthetic" || len(*bodies) != before+1 {
			t.Fatalf("%s: %+v %v", id, sent, err)
		}
		body := (*bodies)[before]
		if _, hasTo := body["to"]; hasTo || body["recipient"] != id || body["messaging_product"] != "whatsapp" || body["type"] != "text" || body["recipient_type"] != "individual" || body["text"].(map[string]any)["body"] != "hello" || len(body) != 5 {
			t.Errorf("%s: wrong body %#v", id, body)
		}
	}
}

func TestMetaSendRefusesABusinessScopedIDOfAnotherFormBeforeAnyRequest(t *testing.T) {
	client, bodies, _, _ := businessScopedFake(t)
	creds := Credentials{Settings: map[string]string{"whatsapp_phone_number_id": "12345"}, Extra: map[string]Secret{"access_token": "credential"}}
	for _, id := range []string{"", "abc", "US.", "us.123", "USA.123", "US.12 3", "US.123/4", "US.12.34", "US.ENT.", "US.ENT.ENT.1", "US.ENT.1.2", "US." + strings.Repeat("a", 129), "15551234567", "+15551234567", "US.12\n3", "US.é1"} {
		_, err := sendMeta(context.Background(), client, creds, msgsend.Request{Channel: inbound.ChannelWhatsApp, To: "bsuid:" + id, Text: "hello"})
		var failure *msgsend.Error
		if !errors.As(err, &failure) || !failure.Definite || failure.Unsent || failure.Code != apierr.CodeIntegrationMessageRefused {
			t.Errorf("id %q: %v", id, err)
		}
	}
	if len(*bodies) != 0 {
		t.Fatalf("%d requests left for malformed ids", len(*bodies))
	}
}

func TestMetaSendAnswersAClosedWindowAndAnUnacceptedBusinessScopedIDOnlyOnA4xx(t *testing.T) {
	client, bodies, status, response := businessScopedFake(t)
	creds := Credentials{Settings: map[string]string{"whatsapp_phone_number_id": "12345"}, Extra: map[string]Secret{"access_token": "credential"}}
	req := msgsend.Request{Channel: inbound.ChannelWhatsApp, To: "bsuid:US.13491208655302741918", Text: "hello"}
	for _, tc := range []struct {
		status   int
		body     string
		code     apierr.Code
		definite bool
	}{
		{400, `{"error":{"code":131047}}`, apierr.CodeIntegrationMessageWindowClosed, true},
		{400, `{"error":{"code":131062}}`, apierr.CodeIntegrationBusinessScopedReply, true},
		{400, `{"error":{"code":190}}`, apierr.CodeIntegrationCredentialsRefused, true},
		{500, `{"error":{"code":131062}}`, apierr.CodeIntegrationOutcomeUnknown, false},
		{200, `{"error":{"code":131062}}`, apierr.CodeIntegrationOutcomeUnknown, false},
		{500, `{"error":{"code":131047}}`, apierr.CodeIntegrationOutcomeUnknown, false},
		{400, `{"error":{"code":100}}`, apierr.CodeIntegrationOutcomeUnknown, false},
		{200, `{"messages":[]}`, apierr.CodeIntegrationOutcomeUnknown, false},
	} {
		*status, *response = tc.status, tc.body
		before := len(*bodies)
		_, err := sendMeta(context.Background(), client, creds, req)
		var failure *msgsend.Error
		if !errors.As(err, &failure) || failure.Code != tc.code || failure.Definite != tc.definite || failure.Unsent || len(*bodies) != before+1 {
			t.Errorf("%d %s: %v", tc.status, tc.body, err)
		}
	}
}

func TestMetaSendAppliesTheSharedRequestChecksToABusinessScopedRecipient(t *testing.T) {
	client, bodies, _, _ := businessScopedFake(t)
	good := Credentials{Settings: map[string]string{"whatsapp_phone_number_id": "12345"}, Extra: map[string]Secret{"access_token": "credential"}}
	noNumber := Credentials{Settings: map[string]string{}, Extra: map[string]Secret{"access_token": "credential"}}
	for name, tc := range map[string]struct {
		creds Credentials
		text  string
	}{
		"empty text":     {good, ""},
		"oversized text": {good, strings.Repeat("a", 4097)},
		"invalid text":   {good, "\xff"},
		"no phone ID":    {noNumber, "hello"},
	} {
		_, err := sendMeta(context.Background(), client, tc.creds, msgsend.Request{Channel: inbound.ChannelWhatsApp, To: "bsuid:US.13491208655302741918", Text: tc.text})
		var failure *msgsend.Error
		if !errors.As(err, &failure) || !failure.Definite || failure.Code != apierr.CodeIntegrationMessageRefused {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(*bodies) != 0 {
		t.Fatalf("%d requests left", len(*bodies))
	}
}
