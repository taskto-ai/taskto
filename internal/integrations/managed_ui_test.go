package integrations

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/oauthbrokerclient"
)

func clientlessBody(name string, settings map[string]string, secrets map[string]string) map[string]any {
	body := map[string]any{"provider": "google_drive", "name": name, "display_name": "Drive " + name}
	if settings != nil {
		body["settings"] = settings
	}
	if secrets != nil {
		body["secrets"] = secrets
	}
	return body
}

func (m *managedHTTP) status(t *testing.T, c *client) ConnectionStatus {
	t.Helper()
	rec := c.do(http.MethodGet, wsPath(m.ws, fmt.Sprintf("integrations/%d/connection", m.id)), nil)
	expect(t, rec, http.StatusOK)
	return decode[ConnectionStatus](t, rec)
}

func (m *managedHTTP) connect(t *testing.T, c *client) {
	t.Helper()
	started := m.start(t, c)
	expect(t, c.do(http.MethodPost, m.route+"/"+started.Handoff+"/finish", nil), http.StatusOK)
}

func TestTheRegistryTellsWhetherManagedSignInIsOn(t *testing.T) {
	on := newManagedHTTPWith(t, nil, true)
	rec := on.owner.do(http.MethodGet, wsPath(on.ws, "integration-providers"), nil)
	expect(t, rec, http.StatusOK)
	if !decode[Registry](t, rec).ManagedSignIn {
		t.Fatal("managed sign-in is on and the registry says it is not")
	}
	e := newEnv(t, "https://work.example")
	owner, ws := e.setup()
	rec = owner.do(http.MethodGet, wsPath(ws, "integration-providers"), nil)
	expect(t, rec, http.StatusOK)
	if decode[Registry](t, rec).ManagedSignIn {
		t.Fatal("the registry offers managed sign-in without a broker")
	}
}

func TestAGoogleDriveHasNoClientOnlyWhenManagedSignInIsOnAndNeitherPartIsGiven(t *testing.T) {
	m := newManagedHTTPWith(t, nil, true)
	cases := []struct {
		name     string
		settings map[string]string
		secrets  map[string]string
		status   int
		code     string
	}{
		{"neither", map[string]string{}, nil, http.StatusCreated, ""},
		{"no settings at all", nil, nil, http.StatusCreated, ""},
		{"only the client ID", map[string]string{SettingClientID: googleTestClientID}, nil, http.StatusBadRequest, "integration_secret_required"},
		{"only the client secret", map[string]string{}, map[string]string{SecretClientSecret: oauthClientSecret}, http.StatusBadRequest, "integration_setting_invalid"},
		{"a domain restriction", map[string]string{settingHostedDomain: "example.com"}, nil, http.StatusBadRequest, "integration_setting_invalid"},
		{"both", map[string]string{SettingClientID: googleTestClientID}, map[string]string{SecretClientSecret: oauthClientSecret}, http.StatusCreated, ""},
	}
	for i, tc := range cases {
		rec := m.owner.do(http.MethodPost, wsPath(m.ws, "integrations"), clientlessBody(fmt.Sprintf("case%d", i), tc.settings, tc.secrets))
		if tc.code == "" {
			expect(t, rec, tc.status)
			continue
		}
		expectCode(t, rec, tc.status, tc.code)
	}
	expectCode(t, m.owner.do(http.MethodPost, wsPath(m.ws, "integrations"), map[string]any{"provider": "stripe", "name": "pay"}), http.StatusBadRequest, "integration_secret_required")
	microsoft := map[string]any{"provider": "microsoft_files", "name": "files", "settings": map[string]string{microsoftDownloadHostsSetting: "download.example.test"}}
	expectCode(t, m.owner.do(http.MethodPost, wsPath(m.ws, "integrations"), microsoft), http.StatusBadRequest, "integration_setting_invalid")
}

func TestAGoogleDriveWithNoClientIsRefusedWithoutABroker(t *testing.T) {
	e := newEnv(t, "https://work.example")
	owner, ws := e.setup()
	expectCode(t, owner.do(http.MethodPost, wsPath(ws, "integrations"), clientlessBody("plain", map[string]string{}, nil)), http.StatusBadRequest, "integration_setting_invalid")
	expectCode(t, owner.do(http.MethodPost, wsPath(ws, "integrations"), clientlessBody("plain", nil, nil)), http.StatusBadRequest, "integration_setting_invalid")
}

func TestAClientIDAndSecretOnlyChangeTogetherOnAnIntegration(t *testing.T) {
	m := newManagedHTTPWith(t, nil, true)
	path := wsPath(m.ws, fmt.Sprintf("integrations/%d", m.id))
	expect(t, m.owner.do(http.MethodPatch, path, map[string]any{"display_name": "Renamed"}), http.StatusOK)
	expectCode(t, m.owner.do(http.MethodPatch, path, map[string]any{"settings": map[string]string{SettingClientID: googleTestClientID}}), http.StatusBadRequest, "integration_secret_required")
	expectCode(t, m.owner.do(http.MethodPatch, path, map[string]any{"secrets": map[string]string{SecretClientSecret: oauthClientSecret}}), http.StatusBadRequest, "integration_setting_invalid")
	expectCode(t, m.owner.do(http.MethodPatch, path, map[string]any{"settings": map[string]string{settingHostedDomain: "example.com"}}), http.StatusBadRequest, "integration_setting_invalid")
	if s := m.status(t, m.member); !s.ManagedAvailable || s.CustomAvailable {
		t.Fatalf("a refused change altered the integration: %+v", s)
	}
	expect(t, m.owner.do(http.MethodPatch, path, map[string]any{"settings": map[string]string{SettingClientID: googleTestClientID}, "secrets": map[string]string{SecretClientSecret: oauthClientSecret}}), http.StatusOK)
	if s := m.status(t, m.member); s.ManagedAvailable || !s.CustomAvailable {
		t.Fatalf("an integration with its own client offers managed sign-in: %+v", s)
	}
}

func TestTheStatusSaysWhichWaysToConnectAnIntegrationOffers(t *testing.T) {
	managed := newManagedHTTPWith(t, nil, true)
	if s := managed.status(t, managed.member); s.State != "disconnected" || !s.ManagedAvailable || s.CustomAvailable || s.Account != "" {
		t.Fatalf("clientless = %+v", s)
	}
	own := newManagedHTTPWith(t, nil, false)
	if s := own.status(t, own.member); s.State != "disconnected" || s.ManagedAvailable || !s.CustomAvailable {
		t.Fatalf("with a client = %+v", s)
	}
	domain := newManagedHTTPWith(t, map[string]string{settingHostedDomain: "example.com"}, false)
	if s := domain.status(t, domain.member); s.ManagedAvailable {
		t.Fatalf("a domain-restricted integration offers managed sign-in: %+v", s)
	}
	managed.e.svc.managedBroker = nil
	if s := managed.status(t, managed.member); s.ManagedAvailable || s.CustomAvailable {
		t.Fatalf("without a broker = %+v", s)
	}
}

func TestAnIntegrationHoldingPartOfAClientNeverOffersManagedSignIn(t *testing.T) {
	m := newManagedHTTPWith(t, nil, false)
	if _, err := m.e.db.Exec(`UPDATE integrations SET settings = '{}' WHERE id = ?`, m.id); err != nil {
		t.Fatal(err)
	}
	if s := m.status(t, m.member); s.ManagedAvailable || s.CustomAvailable {
		t.Fatalf("a client secret with no client ID = %+v", s)
	}
	if _, err := m.e.db.Exec(`DELETE FROM integration_secrets WHERE integration_id = ?`, m.id); err != nil {
		t.Fatal(err)
	}
	if _, err := m.e.db.Exec(`UPDATE integrations SET settings = ? WHERE id = ?`, fmt.Sprintf(`{%q:%q}`, SettingClientID, googleTestClientID), m.id); err != nil {
		t.Fatal(err)
	}
	if s := m.status(t, m.member); s.ManagedAvailable || s.CustomAvailable {
		t.Fatalf("a client ID with no client secret = %+v", s)
	}
	if _, err := m.e.db.Exec(`UPDATE integrations SET settings = '{}' WHERE id = ?`, m.id); err != nil {
		t.Fatal(err)
	}
	if s := m.status(t, m.member); !s.ManagedAvailable {
		t.Fatalf("an integration with no client = %+v", s)
	}
	if _, err := m.e.db.Exec(`UPDATE integrations SET settings = ? WHERE id = ?`, `{"hosted_domain":"example.com"}`, m.id); err != nil {
		t.Fatal(err)
	}
	if s := m.status(t, m.member); s.ManagedAvailable {
		t.Fatalf("a domain restriction with no client = %+v", s)
	}
}

func TestACheckOfAnIntegrationWithNoClientPassesOnlyWithABroker(t *testing.T) {
	m := newManagedHTTPWith(t, nil, true)
	route := wsPath(m.ws, fmt.Sprintf("integrations/%d/check", m.id))
	rec := m.owner.do(http.MethodPost, route, nil)
	expect(t, rec, http.StatusOK)
	if !decode[CheckResult](t, rec).OK {
		t.Fatalf("check = %s", rec.Body.String())
	}
	m.e.svc.managedBroker = nil
	rec = m.owner.do(http.MethodPost, route, nil)
	expect(t, rec, http.StatusOK)
	if got := decode[CheckResult](t, rec); got.OK || got.Code != apierr.CodeIntegrationSettingInvalid {
		t.Fatalf("check without a broker = %+v", got)
	}
}

func TestAMemberSeesTheirOwnGoogleAccountAndNobodyElsesDoes(t *testing.T) {
	m := newManagedHTTPWith(t, nil, true)
	m.connect(t, m.member)
	if got := m.status(t, m.member); got.State != "connected" || got.Account != "member.google@example.com" {
		t.Fatalf("own status = %+v", got)
	}
	m.about.mu.Lock()
	m.about.email = "other.google@example.com"
	m.about.mu.Unlock()
	m.connect(t, m.other)
	if got := m.status(t, m.other); got.Account != "other.google@example.com" {
		t.Fatalf("other's status = %+v", got)
	}
	if got := m.status(t, m.member); got.Account != "member.google@example.com" {
		t.Fatalf("a second member's connection changed the first's account: %+v", got)
	}
	if got := m.status(t, m.owner); got.State != "disconnected" || got.Account != "" {
		t.Fatalf("a member without a connection sees an account: %+v", got)
	}
	rec := m.owner.do(http.MethodGet, wsPath(m.ws, fmt.Sprintf("integrations/%d", m.id)), nil)
	list := m.owner.do(http.MethodGet, wsPath(m.ws, "integrations"), nil)
	for name, body := range map[string]string{"the admin's integration": rec.Body.String(), "the admin's list": list.Body.String(), "the log": m.e.logs.String()} {
		if strings.Contains(body, "google@example.com") {
			t.Fatalf("%s holds a member's Google account", name)
		}
	}
	for _, row := range m.e.events(m.ws, "") {
		if strings.Contains(fmt.Sprint(row.Details), "google@example.com") {
			t.Fatalf("an audit event holds a Google account: %+v", row)
		}
	}
}

func TestTheAccountIsReadFromDriveOnceWithTheNewTokenOnlyAtAFinishThatSaves(t *testing.T) {
	m := newManagedHTTPWith(t, nil, true)
	pending := true
	m.b.result = func(string) (oauthbrokerclient.Tokens, error) {
		if pending {
			return oauthbrokerclient.Tokens{}, oauthbrokerclient.ErrPending
		}
		return oauthbrokerclient.Tokens{AccessToken: managedAccess, RefreshToken: managedRefresh, TokenType: "Bearer", ExpiresAt: time.Now().Add(time.Hour)}, nil
	}
	started := m.start(t, m.member)
	expect(t, m.member.do(http.MethodPost, m.route+"/"+started.Handoff+"/finish", nil), http.StatusAccepted)
	if m.about.callCount() != 0 {
		t.Fatal("a pending finish asked Google for the account")
	}
	pending = false
	expect(t, m.member.do(http.MethodPost, m.route+"/"+started.Handoff+"/finish", nil), http.StatusOK)
	m.about.mu.Lock()
	defer m.about.mu.Unlock()
	if len(m.about.calls) != 1 || m.about.calls[0] != "Bearer "+managedAccess || m.about.fields[0] != "/drive/v3/about?user(emailAddress)" {
		t.Fatalf("drive calls = %v %v", m.about.calls, m.about.fields)
	}
}

func TestAnAccountGoogleDoesNotGiveIsLeftEmptyAndTheConnectionStillSaves(t *testing.T) {
	long := strings.Repeat("a", 310) + "@example.com"
	cases := []struct {
		name   string
		status int
		body   string
		email  string
	}{
		{"drive refuses", http.StatusForbidden, "", ""},
		{"drive fails", http.StatusInternalServerError, "", ""},
		{"not JSON", 0, "not json", ""},
		{"no user", 0, `{"user":{}}`, ""},
		{"a control character", 0, `{"user":{"emailAddress":"a\u0007b@example.com"}}`, ""},
		{"a space", 0, `{"user":{"emailAddress":"a b@example.com"}}`, ""},
		{"a no-break space the address parser accepts", 0, `{"user":{"emailAddress":"a\u00a0b@example.com"}}`, ""},
		{"a control character the address parser accepts", 0, `{"user":{"emailAddress":"a\u009fb@example.com"}}`, ""},
		{"not an address", 0, `{"user":{"emailAddress":"not-an-email"}}`, ""},
		{"a name with an address", 0, `{"user":{"emailAddress":"Someone <a@example.com>"}}`, ""},
		{"too long", 0, "", long},
		{"too big a reply", 0, `{"user":{"emailAddress":"x@example.com"},"pad":"` + strings.Repeat("p", 8<<10) + `"}`, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := newManagedHTTPWith(t, nil, true)
			m.about.status, m.about.body, m.about.email = tc.status, tc.body, tc.email
			m.connect(t, m.member)
			if got := m.status(t, m.member); got.State != "connected" || got.Account != "" {
				t.Fatalf("status = %+v", got)
			}
			if !m.connectionOf(m.member) || m.connectionAudits() != 1 {
				t.Fatal("the connection was not saved once")
			}
		})
	}
}

func TestAFinishThatDoesNotSaveReadsAndStoresNoAccount(t *testing.T) {
	m := newManagedHTTPWith(t, nil, true)
	started := m.start(t, m.member)
	m.b.result = func(string) (oauthbrokerclient.Tokens, error) {
		return oauthbrokerclient.Tokens{}, oauthbrokerclient.ErrAuthorizationFailed
	}
	expectCode(t, m.member.do(http.MethodPost, m.route+"/"+started.Handoff+"/finish", nil), http.StatusBadGateway, "integration_oauth_refused")
	if m.about.callCount() != 0 || m.connectionOf(m.member) {
		t.Fatal("a refused finish read an account or saved a connection")
	}
}

func TestAnEditCannotLeaveHalfAClientOrDropOneAMemberUses(t *testing.T) {
	m := newManagedHTTPWith(t, nil, false)
	path := wsPath(m.ws, fmt.Sprintf("integrations/%d", m.id))
	expectCode(t, m.owner.do(http.MethodPatch, path, map[string]any{"settings": map[string]string{}}), http.StatusBadRequest, "integration_setting_invalid")
	expect(t, m.owner.do(http.MethodPatch, path, map[string]any{"secrets": map[string]string{SecretClientSecret: oauthClientSecret + "-rotated"}}), http.StatusOK)
	expect(t, m.owner.do(http.MethodPatch, path, map[string]any{"settings": map[string]string{SettingClientID: googleTestClientID, settingHostedDomain: "example.com"}}), http.StatusOK)
	if s := m.status(t, m.member); s.ManagedAvailable || !s.CustomAvailable {
		t.Fatalf("a custom client after edits = %+v", s)
	}
}

func TestAnIntegrationWithNoClientCanBeRenamedButNotMadeHalfAClientAfterTheBrokerIsRemoved(t *testing.T) {
	m := newManagedHTTPWith(t, nil, true)
	m.e.svc.managedBroker = nil
	path := wsPath(m.ws, fmt.Sprintf("integrations/%d", m.id))
	expect(t, m.owner.do(http.MethodPatch, path, map[string]any{"display_name": "Renamed"}), http.StatusOK)
	expectCode(t, m.owner.do(http.MethodPatch, path, map[string]any{"settings": map[string]string{}}), http.StatusBadRequest, "integration_setting_invalid")
	expectCode(t, m.owner.do(http.MethodPatch, path, map[string]any{"settings": map[string]string{SettingClientID: googleTestClientID}}), http.StatusBadRequest, "integration_secret_required")
	expect(t, m.owner.do(http.MethodPatch, path, map[string]any{"settings": map[string]string{SettingClientID: googleTestClientID}, "secrets": map[string]string{SecretClientSecret: oauthClientSecret}}), http.StatusOK)
}

func TestAnEmptySecretsObjectReplacesNothingAndAnEmptySettingsObjectNeedsTheBroker(t *testing.T) {
	for name, brokerSet := range map[string]bool{"with the broker": true, "without the broker": false} {
		t.Run(name, func(t *testing.T) {
			m := newManagedHTTPWith(t, nil, true)
			if !brokerSet {
				m.e.svc.managedBroker = nil
			}
			path := wsPath(m.ws, fmt.Sprintf("integrations/%d", m.id))
			before := m.owner.do(http.MethodGet, path, nil).Body.String()
			events := m.e.count(`SELECT count(*) FROM audit_events`)
			expect(t, m.owner.do(http.MethodPatch, path, map[string]any{"secrets": map[string]string{}}), http.StatusOK)
			if after := m.owner.do(http.MethodGet, path, nil).Body.String(); after != before {
				t.Fatalf("an empty secrets object changed the integration:\n%s\n%s", before, after)
			}
			if got := m.e.count(`SELECT count(*) FROM audit_events`); got != events {
				t.Fatalf("an empty secrets object recorded %d audit events", got-events)
			}
			emptySettings := m.owner.do(http.MethodPatch, path, map[string]any{"settings": map[string]string{}})
			if brokerSet {
				expect(t, emptySettings, http.StatusOK)
			} else {
				expectCode(t, emptySettings, http.StatusBadRequest, "integration_setting_invalid")
			}
		})
	}
}

func managedChanges(t *testing.T) map[string]func(m *managedHTTP) {
	return map[string]func(m *managedHTTP){
		"the login ended": func(m *managedHTTP) {
			if _, err := m.e.db.Exec(`DELETE FROM sessions WHERE user_id = ?`, m.member.id); err != nil {
				t.Fatal(err)
			}
		},
		"the integration was edited": func(m *managedHTTP) {
			expect(t, m.owner.do(http.MethodPatch, wsPath(m.ws, fmt.Sprintf("integrations/%d", m.id)), map[string]any{"display_name": "Edited"}), http.StatusOK)
		},
		"the integration was switched off": func(m *managedHTTP) {
			expect(t, m.owner.do(http.MethodPatch, wsPath(m.ws, fmt.Sprintf("integrations/%d", m.id)), map[string]any{"disabled": true}), http.StatusOK)
		},
	}
}

func TestAFinishWhoseAccountLookupIsHeldSavesNothingIfTheMemberOrTheIntegrationChanged(t *testing.T) {
	for name, change := range managedChanges(t) {
		t.Run(name, func(t *testing.T) {
			m := newManagedHTTPWith(t, nil, true)
			m.about.enter, m.about.hold = make(chan struct{}), make(chan struct{})
			started := m.start(t, m.member)
			done := make(chan int, 1)
			go func() {
				done <- m.member.do(http.MethodPost, m.route+"/"+started.Handoff+"/finish", nil).Code
			}()
			<-m.about.enter
			change(m)
			close(m.about.hold)
			if code := <-done; code == http.StatusOK {
				t.Fatal("the finish reported a connection")
			}
			if m.connectionOf(m.member) || m.connectionAudits() != 0 {
				t.Fatal("a connection or its audit event was written")
			}
		})
	}
}

func TestAFinishWhoseBrokerReplyIsHeldAcrossAChangeAsksGoogleForNothing(t *testing.T) {
	for name, change := range managedChanges(t) {
		t.Run(name, func(t *testing.T) {
			m := newManagedHTTPWith(t, nil, true)
			enter, hold := make(chan struct{}), make(chan struct{})
			m.b.result = func(string) (oauthbrokerclient.Tokens, error) {
				enter <- struct{}{}
				<-hold
				return oauthbrokerclient.Tokens{AccessToken: managedAccess, RefreshToken: managedRefresh, TokenType: "Bearer", ExpiresAt: time.Now().Add(time.Hour)}, nil
			}
			started := m.start(t, m.member)
			done := make(chan int, 1)
			go func() {
				done <- m.member.do(http.MethodPost, m.route+"/"+started.Handoff+"/finish", nil).Code
			}()
			<-enter
			time.Sleep(5 * time.Millisecond)
			change(m)
			close(hold)
			if code := <-done; code == http.StatusOK {
				t.Fatal("the finish reported a connection")
			}
			if m.about.callCount() != 0 {
				t.Fatal("a finish that was out of date asked Google for the account")
			}
			if m.connectionOf(m.member) || m.connectionAudits() != 0 {
				t.Fatal("a connection or its audit event was written")
			}
		})
	}
}

type deadlineRecorder struct {
	next      http.RoundTripper
	deadlines chan time.Time
}

func (d deadlineRecorder) RoundTrip(r *http.Request) (*http.Response, error) {
	deadline, ok := r.Context().Deadline()
	if !ok {
		deadline = time.Time{}
	}
	d.deadlines <- deadline
	return d.next.RoundTrip(r)
}

func TestTheAccountLookupHasADeadlineOfItsOwn(t *testing.T) {
	m := newManagedHTTPWith(t, nil, true)
	deadlines := make(chan time.Time, 4)
	m.e.svc.clientOpts = append(m.e.svc.clientOpts, func(c *Client) {
		c.http.Transport = deadlineRecorder{next: c.http.Transport, deadlines: deadlines}
	})
	before := time.Now()
	m.connect(t, m.member)
	deadline := <-deadlines
	if deadline.IsZero() || deadline.After(before.Add(accountTimeout+time.Second)) {
		t.Fatalf("the account lookup's deadline = %v, started at %v", deadline, before)
	}
}

func TestOnlyAGoogleDriveWithNoClientOffersManagedSignIn(t *testing.T) {
	s := &Service{managedBroker: &httpBroker{}}
	secret := map[string]string{SecretClientSecret: secretSet}
	cases := []struct {
		name string
		rec  record
		want bool
	}{
		{"a drive with no client", record{Provider: "google_drive"}, true},
		{"another provider with no client", record{Provider: "microsoft_files"}, false},
		{"a client ID and no secret", record{Provider: "google_drive", Settings: map[string]string{SettingClientID: googleTestClientID}}, false},
		{"a secret and no client ID", record{Provider: "google_drive", Secrets: secret}, false},
		{"a domain and no client", record{Provider: "google_drive", Settings: map[string]string{settingHostedDomain: "example.com"}}, false},
	}
	for _, tc := range cases {
		if got := s.managedOnly(tc.rec); got != tc.want {
			t.Errorf("%s: managedOnly = %v", tc.name, got)
		}
	}
	if (&Service{}).managedOnly(record{Provider: "google_drive"}) {
		t.Error("managedOnly without a broker")
	}
}

func TestDriveGrantsFollowTheConnectionAndHideUnknownValues(t *testing.T) {
	m := newManagedHTTPWith(t, nil, true)
	m.connect(t, m.member)
	status := m.status(t, m.member)
	if status.DriveSource != "managed" || strings.Join(status.DriveScopes, ",") != "drive.readonly" {
		t.Fatalf("managed Drive status = %+v", status)
	}
	if _, err := m.e.db.Exec(`UPDATE integration_connections SET scopes = ? WHERE integration_id = ? AND user_id = ?`, `["email","opaque","openid","email"]`, m.id, m.member.id); err != nil {
		t.Fatal(err)
	}
	status = m.status(t, m.member)
	if strings.Join(status.DriveScopes, ",") != "openid,email" {
		t.Fatalf("stored scopes outside the known set reached the client: %+v", status.DriveScopes)
	}
}
