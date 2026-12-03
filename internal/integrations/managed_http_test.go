package integrations

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/egress"
	"taskto.ai/taskto/internal/oauthbrokerclient"
)

const (
	managedAccess  = "managed-access-value"
	managedRefresh = "managed-refresh-value"
)

type httpBroker struct {
	mu        sync.Mutex
	starts    int
	polls     []string
	startErr  error
	startHook func()
	leakPoll  bool
	leakAs    func(poll string) string
	issued    []string
	consents  []string
	result    func(poll string) (oauthbrokerclient.Tokens, error)
}

func (b *httpBroker) Origin() string { return testBrokerOrigin }

func (b *httpBroker) Start(context.Context) (oauthbrokerclient.Start, error) {
	if b.startHook != nil {
		b.startHook()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.startErr != nil {
		return oauthbrokerclient.Start{}, b.startErr
	}
	b.starts++
	poll := managedPoll(b.starts)
	b.issued = append(b.issued, poll)
	consent := "https://accounts.google.com/o/oauth2/v2/auth?n=" + fmt.Sprint(b.starts)
	if b.leakPoll {
		consent += "&leak=" + poll
	}
	if b.leakAs != nil {
		consent += "&leak=" + b.leakAs(poll)
	}
	b.consents = append(b.consents, consent)
	return oauthbrokerclient.Start{AuthorizationURL: consent, Poll: poll}, nil
}

func managedPoll(n int) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("managed-poll-value-%d", n)))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func (b *httpBroker) leaked(text string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, poll := range b.issued {
		if strings.Contains(text, poll) {
			return true
		}
	}
	return false
}

func (b *httpBroker) lastConsent() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.consents[len(b.consents)-1]
}

func (b *httpBroker) Result(_ context.Context, poll string) (oauthbrokerclient.Tokens, error) {
	b.mu.Lock()
	b.polls = append(b.polls, poll)
	result := b.result
	b.mu.Unlock()
	return result(poll)
}

func (b *httpBroker) pollCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.polls)
}

type fakeAbout struct {
	mu     sync.Mutex
	email  string
	status int
	body   string
	calls  []string
	fields []string
	enter  chan struct{}
	hold   chan struct{}
}

func (f *fakeAbout) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.calls = append(f.calls, r.Header.Get("Authorization"))
	f.fields = append(f.fields, r.URL.Path+"?"+r.URL.Query().Get("fields"))
	enter, hold := f.enter, f.hold
	f.mu.Unlock()
	if hold != nil {
		enter <- struct{}{}
		<-hold
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.status != 0 {
		w.WriteHeader(f.status)
		return
	}
	if f.body != "" {
		_, _ = io.WriteString(w, f.body)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": map[string]string{"emailAddress": f.email}})
}

func (f *fakeAbout) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

type managedHTTP struct {
	about  *fakeAbout
	e      *env
	b      *httpBroker
	owner  *client
	member *client
	other  *client
	ws     int64
	id     int64
	route  string
}

func newManagedHTTP(t *testing.T, settings map[string]string) *managedHTTP {
	t.Helper()
	return newManagedHTTPWith(t, settings, false)
}

func newManagedHTTPWith(t *testing.T, settings map[string]string, clientless bool) *managedHTTP {
	t.Helper()
	b := &httpBroker{}
	b.result = func(string) (oauthbrokerclient.Tokens, error) {
		return oauthbrokerclient.Tokens{AccessToken: managedAccess, RefreshToken: managedRefresh, TokenType: "Bearer", ExpiresAt: time.Now().Add(time.Hour)}, nil
	}
	about := &fakeAbout{email: "member.google@example.com"}
	drive := httptest.NewServer(about)
	t.Cleanup(drive.Close)
	policy := egress.MustParse("127.0.0.1")
	e := newEnvWith(t, Options{
		PublicURL: "https://work.example", ManagedBroker: b, ManagedRefresher: nil, Egress: &policy,
		ClientOptions: []ClientOption{WithTestEndpoint(strings.TrimPrefix(drive.URL, "http://"))},
	})
	owner, ws := e.setup()
	member := e.invite(owner, ws, "member@example.com", "member")
	other := e.invite(owner, ws, "other@example.com", "member")
	body := oauthBody("drive")
	body["provider"] = "google_drive"
	if settings == nil {
		settings = map[string]string{}
	}
	if clientless {
		delete(body, "secrets")
	} else {
		settings[SettingClientID] = googleTestClientID
	}
	body["settings"] = settings
	in := e.create(owner, ws, body)
	shared := e.sharedSpace(owner, ws, "Team")
	for _, c := range []*client{member, other} {
		expect(t, owner.do(http.MethodPost, wsPath(ws, fmt.Sprintf("spaces/%d/members", shared)), map[string]any{"user_id": c.id, "role": "viewer"}), http.StatusNoContent)
	}
	expect(t, owner.do(http.MethodPut, wsPath(ws, fmt.Sprintf("integrations/%d/spaces", in.ID)), map[string]any{"spaces": []int64{shared}}), http.StatusOK)
	m := &managedHTTP{about: about, e: e, b: b, owner: owner, member: member, other: other, ws: ws, id: in.ID}
	m.route = wsPath(ws, fmt.Sprintf("integrations/%d/managed-connect", in.ID))
	return m
}

func (m *managedHTTP) connectionOf(c *client) bool {
	return m.e.count(`SELECT count(*) FROM integration_connections WHERE integration_id = ? AND user_id = ?`, m.id, c.id) == 1
}

func (m *managedHTTP) connectionAudits() int {
	return m.e.count(`SELECT count(*) FROM audit_events WHERE action = ?`, audit.IntegrationConnectionCreated)
}

func (m *managedHTTP) start(t *testing.T, c *client) ManagedConnectStart {
	t.Helper()
	rec := c.do(http.MethodPost, m.route, nil)
	expect(t, rec, http.StatusOK)
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("a start reply can be cached")
	}
	return decode[ManagedConnectStart](t, rec)
}

func TestManagedRoutesAreNotMountedWithoutABroker(t *testing.T) {
	e := newEnv(t, "https://work.example")
	owner, ws := e.setup()
	route := wsPath(ws, "integrations/1/managed-connect")
	if rec := owner.do(http.MethodPost, route, nil); rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "integration_not_found") {
		t.Fatalf("start with no broker = %d %s", rec.Code, rec.Body.String())
	}
	if rec := owner.do(http.MethodPost, route+"/x/finish", nil); rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "integration_not_found") {
		t.Fatalf("finish with no broker = %d %s", rec.Code, rec.Body.String())
	}
}

func TestAMemberConnectsThroughTheBrokerAndKeepsTheTokensPrivate(t *testing.T) {
	m := newManagedHTTP(t, nil)
	pending := true
	m.b.result = func(string) (oauthbrokerclient.Tokens, error) {
		if pending {
			return oauthbrokerclient.Tokens{}, oauthbrokerclient.ErrPending
		}
		return oauthbrokerclient.Tokens{AccessToken: managedAccess, RefreshToken: managedRefresh, TokenType: "Bearer", ExpiresAt: time.Now().Add(time.Hour)}, nil
	}
	started := m.start(t, m.member)
	if started.Handoff == "" || m.b.leaked(started.Handoff) || !strings.HasPrefix(started.URL, "https://accounts.google.com/o/oauth2/v2/auth") {
		t.Fatalf("start = %+v", started)
	}
	rec := m.member.do(http.MethodPost, m.route+"/"+started.Handoff+"/finish", nil)
	expect(t, rec, http.StatusAccepted)
	if decode[ManagedConnectResult](t, rec).State != "pending" || m.connectionOf(m.member) || m.connectionAudits() != 0 {
		t.Fatal("a pending finish saved something")
	}
	pending = false
	rec = m.member.do(http.MethodPost, m.route+"/"+started.Handoff+"/finish", nil)
	expect(t, rec, http.StatusOK)
	if rec.Header().Get("Cache-Control") != "no-store" || decode[ManagedConnectResult](t, rec).State != "connected" {
		t.Fatalf("finish = %s", rec.Body.String())
	}
	if !m.connectionOf(m.member) || m.connectionOf(m.other) || m.connectionOf(m.owner) {
		t.Fatal("the connection is not the caller's alone")
	}
	src, err := m.e.svc.TokenFor(context.Background(), m.ws, m.id, m.member.id)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := src.Token()
	if err != nil || tok.AccessToken != managedAccess || tok.RefreshToken != managedRefresh {
		t.Fatalf("stored token: %v", err)
	}
	if held := m.e.heldBy(connectActor{workspace: m.ws, integration: m.id, user: m.member.id}); !held.Managed {
		t.Fatal("the connection is not marked managed")
	}
	rows := m.e.events(m.ws, audit.IntegrationConnectionCreated)
	if len(rows) != 1 || rows[0].ActorID == nil || *rows[0].ActorID != m.member.id {
		t.Fatalf("audit rows = %+v", rows)
	}
	expectCode(t, m.member.do(http.MethodPost, m.route+"/"+started.Handoff+"/finish", nil), http.StatusBadRequest, "integration_oauth_state")
	for name, text := range map[string]string{"a response": m.e.bodies.String(), "the log": m.e.logs.String()} {
		for _, secret := range []string{managedAccess, managedRefresh} {
			if strings.Contains(text, secret) {
				t.Errorf("%s carries %q", name, secret)
			}
		}
		if m.b.leaked(text) {
			t.Errorf("%s carries the poll value", name)
		}
	}
	var details string
	if err := m.e.db.QueryRow(`SELECT details FROM audit_events WHERE action = ?`, audit.IntegrationConnectionCreated).Scan(&details); err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{managedAccess, managedRefresh, started.Handoff} {
		if strings.Contains(details, secret) {
			t.Errorf("the audit event carries %q", secret)
		}
	}
	if m.b.leaked(details) {
		t.Error("the audit event carries the poll value")
	}
}

func TestManagedRoutesNeedABrowserSessionOfAMemberWhoReadsTheIntegration(t *testing.T) {
	m := newManagedHTTP(t, nil)
	rec := m.member.do(http.MethodPost, wsPath(m.ws, "tokens"), map[string]any{"name": "t"})
	expect(t, rec, http.StatusCreated)
	token := &client{e: m.e, bearer: decode[auth.TokenCreated](t, rec).Secret}
	expectCode(t, token.do(http.MethodPost, m.route, nil), http.StatusForbidden, "token_refused")
	expectCode(t, token.do(http.MethodPost, m.route+"/x/finish", nil), http.StatusForbidden, "token_refused")
	expectCode(t, (&client{e: m.e}).do(http.MethodPost, m.route, nil), http.StatusUnauthorized, "not_logged_in")

	_, otherWS := m.e.otherWorkspace(m.owner)
	foreign := wsPath(otherWS, fmt.Sprintf("integrations/%d/managed-connect", m.id))
	expectCode(t, m.owner.do(http.MethodPost, foreign, nil), http.StatusNotFound, "integration_not_found")

	expect(t, m.owner.do(http.MethodPut, wsPath(m.ws, fmt.Sprintf("integrations/%d/spaces", m.id)), map[string]any{"spaces": []int64{m.e.privateSpace(m.owner, m.ws)}}), http.StatusOK)
	expectCode(t, m.member.do(http.MethodPost, m.route, nil), http.StatusNotFound, "integration_not_found")
	if m.b.starts != 0 || m.b.pollCount() != 0 {
		t.Fatal("a refused request reached the broker")
	}
	expect(t, m.owner.do(http.MethodPatch, wsPath(m.ws, fmt.Sprintf("integrations/%d", m.id)), map[string]any{"disabled": true}), http.StatusOK)
	expectCode(t, m.owner.do(http.MethodPost, m.route, nil), http.StatusNotFound, "integration_not_found")
	expectCode(t, m.owner.do(http.MethodPost, wsPath(m.ws, "integrations/abc/managed-connect"), nil), http.StatusNotFound, "integration_not_found")
	if m.b.starts != 0 || m.connectionAudits() != 0 {
		t.Fatal("a refused request had an effect")
	}
}

func TestAHandoffCannotBeFinishedByAnotherPersonSessionOrIntegration(t *testing.T) {
	m := newManagedHTTP(t, nil)
	started := m.start(t, m.member)
	expectCode(t, m.other.do(http.MethodPost, m.route+"/"+started.Handoff+"/finish", nil), http.StatusBadRequest, "integration_oauth_state")
	again := &client{e: m.e}
	expect(t, again.do(http.MethodPost, "/api/login", map[string]string{"email": "member@example.com", "password": password}), http.StatusOK)
	expectCode(t, again.do(http.MethodPost, m.route+"/"+started.Handoff+"/finish", nil), http.StatusBadRequest, "integration_oauth_state")
	second := m.e.create(m.owner, m.ws, func() map[string]any {
		body := oauthBody("drive-two")
		body["provider"] = "google_drive"
		body["settings"] = map[string]string{SettingClientID: googleTestClientID}
		return body
	}())
	expect(t, m.owner.do(http.MethodPut, wsPath(m.ws, fmt.Sprintf("integrations/%d/spaces", second.ID)), map[string]any{"spaces": []int64{m.e.privateSpace(m.owner, m.ws)}}), http.StatusOK)
	otherIntegration := wsPath(m.ws, fmt.Sprintf("integrations/%d/managed-connect/%s/finish", second.ID, started.Handoff))
	if rec := m.member.do(http.MethodPost, otherIntegration, nil); rec.Code == http.StatusOK || rec.Code == http.StatusAccepted {
		t.Fatalf("a handoff finished another integration: %d", rec.Code)
	}
	if m.b.pollCount() != 0 || m.connectionOf(m.member) || m.connectionOf(m.other) || m.connectionAudits() != 0 {
		t.Fatal("a wrong caller reached the broker or saved a connection")
	}
	expect(t, m.member.do(http.MethodPost, m.route+"/"+started.Handoff+"/finish", nil), http.StatusOK)
	if !m.connectionOf(m.member) || m.connectionOf(m.other) {
		t.Fatal("the owner of the handoff did not get the connection")
	}
}

func TestAnIntegrationThatLimitsTheDomainRefusesManagedSignIn(t *testing.T) {
	m := newManagedHTTP(t, map[string]string{settingHostedDomain: "example.com"})
	expectCode(t, m.member.do(http.MethodPost, m.route, nil), http.StatusConflict, "integration_managed_unavailable")
	if m.b.starts != 0 {
		t.Fatal("the broker was contacted for a domain-limited integration")
	}
	expect(t, m.owner.do(http.MethodPut, wsPath(m.ws, fmt.Sprintf("integrations/%d/spaces", m.id)), map[string]any{"spaces": []int64{m.e.privateSpace(m.owner, m.ws)}}), http.StatusOK)
	expectCode(t, m.member.do(http.MethodPost, m.route, nil), http.StatusNotFound, "integration_not_found")

	free := newManagedHTTP(t, nil)
	started := free.start(t, free.member)
	expect(t, free.owner.do(http.MethodPatch, wsPath(free.ws, fmt.Sprintf("integrations/%d", free.id)), map[string]any{"settings": map[string]string{SettingClientID: googleTestClientID, settingHostedDomain: "example.com"}}), http.StatusOK)
	expectCode(t, free.member.do(http.MethodPost, free.route+"/"+started.Handoff+"/finish", nil), http.StatusConflict, "integration_managed_unavailable")
	if free.b.pollCount() != 0 || free.connectionOf(free.member) || free.connectionAudits() != 0 {
		t.Fatal("a restriction added after the start was bypassed")
	}
}

func TestANewStartReplacesTheEarlierHandoffAndIsRefusedWhileOneIsBeingPolled(t *testing.T) {
	m := newManagedHTTP(t, nil)
	first := m.start(t, m.member)
	second := m.start(t, m.member)
	expectCode(t, m.member.do(http.MethodPost, m.route+"/"+first.Handoff+"/finish", nil), http.StatusBadRequest, "integration_oauth_state")
	if m.b.pollCount() != 0 {
		t.Fatal("a replaced handoff reached the broker")
	}
	entered, release := make(chan struct{}), make(chan struct{})
	m.b.result = func(string) (oauthbrokerclient.Tokens, error) {
		close(entered)
		<-release
		return oauthbrokerclient.Tokens{AccessToken: managedAccess, RefreshToken: managedRefresh, TokenType: "Bearer", ExpiresAt: time.Now().Add(time.Hour)}, nil
	}
	done := make(chan int, 1)
	go func() { done <- m.member.do(http.MethodPost, m.route+"/"+second.Handoff+"/finish", nil).Code }()
	<-entered
	expectCode(t, m.member.do(http.MethodPost, m.route, nil), http.StatusTooManyRequests, "integration_oauth_state")
	expectCode(t, m.member.do(http.MethodPost, m.route+"/"+second.Handoff+"/finish", nil), http.StatusBadRequest, "integration_oauth_state")
	if m.b.pollCount() != 1 {
		t.Fatalf("broker polls = %d, want one", m.b.pollCount())
	}
	close(release)
	if code := <-done; code != http.StatusOK {
		t.Fatalf("the polled finish = %d", code)
	}
	if m.b.starts != 2 {
		t.Fatalf("a refused start reached the broker: %d starts", m.b.starts)
	}
	if n := m.e.count(`SELECT count(*) FROM integration_connections WHERE integration_id = ?`, m.id); n != 1 {
		t.Fatalf("connections = %d", n)
	}
}

func TestAHandoffWhoseAccessGoesWhileTheBrokerIsPolledSavesNothing(t *testing.T) {
	m := newManagedHTTP(t, nil)
	started := m.start(t, m.member)
	m.b.result = func(string) (oauthbrokerclient.Tokens, error) {
		if _, err := m.e.db.Exec(`DELETE FROM integration_spaces WHERE integration_id = ?`, m.id); err != nil {
			t.Error(err)
		}
		return oauthbrokerclient.Tokens{AccessToken: managedAccess, RefreshToken: managedRefresh, TokenType: "Bearer", ExpiresAt: time.Now().Add(time.Hour)}, nil
	}
	expectCode(t, m.member.do(http.MethodPost, m.route+"/"+started.Handoff+"/finish", nil), http.StatusNotFound, "integration_not_found")
	if m.connectionOf(m.member) || m.connectionAudits() != 0 {
		t.Fatal("a connection or an audit event was written after access was lost")
	}
}

func TestEveryBrokerFailureEndsTheHandoffWithAFixedCodeAndAStartWorksAgain(t *testing.T) {
	for name, tc := range map[string]struct {
		err    error
		status int
		code   string
	}{
		"expired":     {oauthbrokerclient.ErrExpired, http.StatusBadRequest, "integration_oauth_state"},
		"refused":     {oauthbrokerclient.ErrAuthorizationFailed, http.StatusBadGateway, "integration_oauth_refused"},
		"unavailable": {oauthbrokerclient.ErrUnavailable, http.StatusBadGateway, "integration_provider_unreachable"},
		"unexpected":  {errors.New("an error the client never returns"), http.StatusInternalServerError, "internal"},
	} {
		t.Run(name, func(t *testing.T) {
			m := newManagedHTTP(t, nil)
			m.b.result = func(string) (oauthbrokerclient.Tokens, error) { return oauthbrokerclient.Tokens{}, tc.err }
			started := m.start(t, m.member)
			rec := m.member.do(http.MethodPost, m.route+"/"+started.Handoff+"/finish", nil)
			if rec.Code != tc.status || strings.Contains(rec.Body.String(), managedRefresh) {
				t.Fatalf("finish = %d %s", rec.Code, rec.Body.String())
			}
			if tc.code != "internal" {
				expectCode(t, rec, tc.status, tc.code)
			}
			if m.connectionOf(m.member) || m.connectionAudits() != 0 {
				t.Fatal("a failed finish saved something")
			}
			expectCode(t, m.member.do(http.MethodPost, m.route+"/"+started.Handoff+"/finish", nil), http.StatusBadRequest, "integration_oauth_state")
			m.b.result = func(string) (oauthbrokerclient.Tokens, error) {
				return oauthbrokerclient.Tokens{AccessToken: managedAccess, RefreshToken: managedRefresh, TokenType: "Bearer", ExpiresAt: time.Now().Add(time.Hour)}, nil
			}
			retry := m.start(t, m.member)
			expect(t, m.member.do(http.MethodPost, m.route+"/"+retry.Handoff+"/finish", nil), http.StatusOK)
			if strings.Contains(m.e.logs.String(), managedRefresh) {
				t.Fatal("the log carries a token")
			}
		})
	}
}

func TestAStartTheBrokerCannotMakeIsAFixedErrorAndLeavesNothingPending(t *testing.T) {
	m := newManagedHTTP(t, nil)
	m.b.startErr = oauthbrokerclient.ErrUnavailable
	expectCode(t, m.member.do(http.MethodPost, m.route, nil), http.StatusBadGateway, "integration_provider_unreachable")
	m.b.startErr = nil
	m.start(t, m.member)
}

func TestAStartWhileAnotherIsCallingTheBrokerIsRefusedAndMakesNoSecondRemoteHandoff(t *testing.T) {
	m := newManagedHTTP(t, nil)
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	m.b.startHook = func() {
		once.Do(func() {
			close(entered)
			<-release
		})
	}
	done := make(chan int, 1)
	go func() { done <- m.member.do(http.MethodPost, m.route, nil).Code }()
	<-entered
	expectCode(t, m.member.do(http.MethodPost, m.route, nil), http.StatusTooManyRequests, "integration_oauth_state")
	close(release)
	if code := <-done; code != http.StatusOK {
		t.Fatalf("the first start = %d", code)
	}
	if m.b.starts != 1 {
		t.Fatalf("broker starts = %d, want one", m.b.starts)
	}
}

func TestOnePersonCannotMakeMoreBrokerStartsThanTheLimitAllowsAndAnOutageDoesNotCountAgainstThem(t *testing.T) {
	m := newManagedHTTP(t, nil)
	m.b.startErr = oauthbrokerclient.ErrUnavailable
	for range 18 {
		expectCode(t, m.member.do(http.MethodPost, m.route, nil), http.StatusBadGateway, "integration_provider_unreachable")
	}
	m.b.startErr = nil
	for range 6 {
		m.start(t, m.member)
	}
	expectCode(t, m.member.do(http.MethodPost, m.route, nil), http.StatusTooManyRequests, "integration_oauth_state")
	again := &client{e: m.e}
	expect(t, again.do(http.MethodPost, "/api/login", map[string]string{"email": "member@example.com", "password": password}), http.StatusOK)
	expectCode(t, again.do(http.MethodPost, m.route, nil), http.StatusTooManyRequests, "integration_oauth_state")
	if m.b.starts != 6 {
		t.Fatalf("broker starts = %d", m.b.starts)
	}
	m.start(t, m.other)
}

func TestARefusedStartLeavesTheLastHandoffUsable(t *testing.T) {
	m := newManagedHTTP(t, nil)
	var last ManagedConnectStart
	for range 6 {
		last = m.start(t, m.member)
	}
	expectCode(t, m.member.do(http.MethodPost, m.route, nil), http.StatusTooManyRequests, "integration_oauth_state")
	expect(t, m.member.do(http.MethodPost, m.route+"/"+last.Handoff+"/finish", nil), http.StatusOK)
	if !m.connectionOf(m.member) || m.b.pollCount() != 1 {
		t.Fatal("the handoff a refused start left behind did not connect")
	}
}

func TestAnotherProvidersIntegrationIsNotAManagedSignInTarget(t *testing.T) {
	m := newManagedHTTP(t, nil)
	stripe := m.e.create(m.owner, m.ws, stripeBody("pay"))
	var shared int64
	if err := m.e.db.QueryRow(`SELECT space_id FROM integration_spaces WHERE integration_id = ?`, m.id).Scan(&shared); err != nil {
		t.Fatal(err)
	}
	expect(t, m.owner.do(http.MethodPut, wsPath(m.ws, fmt.Sprintf("integrations/%d/spaces", stripe.ID)), map[string]any{"spaces": []int64{shared}}), http.StatusOK)
	route := wsPath(m.ws, fmt.Sprintf("integrations/%d/managed-connect", stripe.ID))
	expectCode(t, m.member.do(http.MethodPost, route, nil), http.StatusNotFound, "integration_not_found")
	if m.b.starts != 0 {
		t.Fatal("the broker was contacted for another provider's integration")
	}
}

func TestAConsentAddressThatCarriesThePollValueIsRefused(t *testing.T) {
	m := newManagedHTTP(t, nil)
	m.b.leakPoll = true
	rec := m.member.do(http.MethodPost, m.route, nil)
	expectCode(t, rec, http.StatusBadGateway, "integration_provider_unreachable")
	if m.b.leaked(rec.Body.String()) {
		t.Fatal("the refusal carries the poll value")
	}
}

func TestAConsentAddressThatCarriesThePollValueEncodedIsRefused(t *testing.T) {
	escape := func(s string) string {
		var out strings.Builder
		for i := 0; i < len(s); i++ {
			fmt.Fprintf(&out, "%%%02X", s[i])
		}
		return out.String()
	}
	layered := func(layers int) func(string) string {
		return func(p string) string {
			p = escape(p[:1]) + p[1:]
			for range layers - 1 {
				p = strings.ReplaceAll(p, "%", "%25")
			}
			return p
		}
	}
	for name, leak := range map[string]func(string) string{
		"percent-encoded":        escape,
		"encoded twice":          func(p string) string { return escape(escape(p)) },
		"mixed":                  func(p string) string { return p[:5] + escape(p[5:]) },
		"with a broken sequence": func(p string) string { return "%zz" + escape(p) },
		"encoded six times":      layered(6),
		"encoded nine times":     layered(9),
	} {
		t.Run(name, func(t *testing.T) {
			m := newManagedHTTP(t, nil)
			m.b.leakAs = leak
			rec := m.member.do(http.MethodPost, m.route, nil)
			expectCode(t, rec, http.StatusBadGateway, "integration_provider_unreachable")
			if poll := m.b.issued[0]; len(poll) != base64.RawURLEncoding.EncodedLen(32) || len(m.b.lastConsent()) > 4096 {
				t.Fatalf("fixture outside the client's limits: poll %d bytes, address %d bytes", len(poll), len(m.b.lastConsent()))
			}
			if m.b.leaked(rec.Body.String()) {
				t.Fatal("the refusal carries the poll value")
			}
		})
	}
}

func TestACrashOrFailureOfTheAuditRecordLeavesNoConnection(t *testing.T) {
	m := newManagedHTTP(t, nil)
	started := m.start(t, m.member)
	if _, err := m.e.db.Exec(`CREATE TRIGGER refuse_audit BEFORE INSERT ON audit_events BEGIN SELECT RAISE(ABORT, 'refused'); END`); err != nil {
		t.Fatal(err)
	}
	if rec := m.member.do(http.MethodPost, m.route+"/"+started.Handoff+"/finish", nil); rec.Code != http.StatusInternalServerError {
		t.Fatalf("finish = %d", rec.Code)
	}
	if n := m.e.count(`SELECT count(*) FROM integration_connections`) + m.e.count(`SELECT count(*) FROM integration_connection_tokens`); n != 0 {
		t.Fatalf("rows left after the audit event failed = %d", n)
	}
}

func TestManagedRoutesRefuseARequestTheCSRFGuardRefuses(t *testing.T) {
	m := newManagedHTTP(t, nil)
	started := m.start(t, m.member)
	for name, headers := range map[string]map[string]string{
		"a body that is not JSON": {"Content-Type": "text/plain", "Sec-Fetch-Site": "same-origin"},
		"cross-site":              {"Content-Type": "application/json", "Sec-Fetch-Site": "cross-site"},
	} {
		for _, path := range []string{m.route, m.route + "/" + started.Handoff + "/finish"} {
			var body io.Reader
			if name == "a body that is not JSON" {
				body = strings.NewReader("x")
			}
			r := httptest.NewRequest(http.MethodPost, path, body)
			r.AddCookie(m.member.cookie)
			for k, v := range headers {
				r.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			m.e.h.ServeHTTP(rec, r)
			if rec.Code < 400 || rec.Code >= 500 {
				t.Errorf("%s on %s = %d", name, path, rec.Code)
			}
		}
	}
	if m.b.starts != 1 || m.b.pollCount() != 0 || m.connectionOf(m.member) {
		t.Fatal("a refused request had an effect")
	}
}

type otherBroker struct{ *fakeManagedRefresher }

func (otherBroker) Origin() string { return "https://another-broker.example.test" }

func TestAManagedTokenIsOnlySentToTheBrokerThatIssuedIt(t *testing.T) {
	m := newManagedHTTP(t, nil)
	a := connectActor{workspace: m.ws, integration: m.id, user: m.member.id}
	statePath := wsPath(m.ws, fmt.Sprintf("integrations/%d/connection", m.id))
	state := func() string {
		rec := m.member.do(http.MethodGet, statePath, nil)
		expect(t, rec, http.StatusOK)
		return decode[ConnectionStatus](t, rec).State
	}
	m.e.saveManaged(a, "held-refresh", m.e.svc.now().Add(tokenSkew/2))

	m.e.svc.managedRefresher = nil
	if state() != "reconnect" {
		t.Fatal("a managed token that cannot be renewed because the broker is off reads as connected")
	}
	if _, err := m.e.managedToken(a); err == nil {
		t.Fatal("a managed token was used with no broker")
	}

	foreign := &fakeManagedRefresher{reply: func(int, string) (oauthbrokerclient.Tokens, error) { return renewed(m.e, "a", "b", time.Hour), nil }}
	m.e.svc.managedRefresher = otherBroker{foreign}
	if state() != "reconnect" {
		t.Fatal("a token of another broker reads as connected")
	}
	if _, err := m.e.managedToken(a); !errors.Is(err, errConnectionExpired) || len(foreign.tokensSent()) != 0 {
		t.Fatalf("a refresh token was sent to a broker that did not issue it: %v", err)
	}

	own := &fakeManagedRefresher{reply: func(int, string) (oauthbrokerclient.Tokens, error) {
		return renewed(m.e, "new-access", "held-refresh", time.Hour), nil
	}}
	m.e.svc.managedRefresher = own
	if state() != "connected" {
		t.Fatal("a renewable managed token does not read as connected")
	}
	if tok, err := m.e.managedToken(a); err != nil || tok.AccessToken != "new-access" || m.e.heldBy(a).Broker != testBrokerOrigin {
		t.Fatalf("renewal by the issuing broker: %v", err)
	}
}

func TestAConnectionMadeThroughTheBrokerIsRenewedOnlyByThatBroker(t *testing.T) {
	m := newManagedHTTP(t, nil)
	m.b.result = func(string) (oauthbrokerclient.Tokens, error) {
		return oauthbrokerclient.Tokens{AccessToken: managedAccess, RefreshToken: managedRefresh, TokenType: "Bearer", ExpiresAt: time.Now().Add(tokenSkew / 2)}, nil
	}
	started := m.start(t, m.member)
	expect(t, m.member.do(http.MethodPost, m.route+"/"+started.Handoff+"/finish", nil), http.StatusOK)
	a := connectActor{workspace: m.ws, integration: m.id, user: m.member.id}

	foreign := &fakeManagedRefresher{reply: func(int, string) (oauthbrokerclient.Tokens, error) { return renewed(m.e, "a", "b", time.Hour), nil }}
	m.e.svc.managedRefresher = otherBroker{foreign}
	if _, err := m.e.managedToken(a); !errors.Is(err, errConnectionExpired) || len(foreign.tokensSent()) != 0 {
		t.Fatalf("a token made through one broker was sent to another: %v", err)
	}
	own := &fakeManagedRefresher{reply: func(int, string) (oauthbrokerclient.Tokens, error) {
		return renewed(m.e, "new-access", managedRefresh, time.Hour), nil
	}}
	m.e.svc.managedRefresher = own
	if tok, err := m.e.managedToken(a); err != nil || tok.AccessToken != "new-access" || len(own.tokensSent()) != 1 {
		t.Fatalf("the issuing broker did not renew: %v", err)
	}
}

func TestAHandoffWhoseIntegrationChangedBeforeTheBrokerIsPolledNeverReachesTheBroker(t *testing.T) {
	m := newManagedHTTP(t, nil)
	started := m.start(t, m.member)
	var shared int64
	if err := m.e.db.QueryRow(`SELECT space_id FROM integration_spaces WHERE integration_id = ?`, m.id).Scan(&shared); err != nil {
		t.Fatal(err)
	}
	expect(t, m.owner.do(http.MethodPut, wsPath(m.ws, fmt.Sprintf("integrations/%d/spaces", m.id)), map[string]any{"spaces": []int64{shared, m.e.privateSpace(m.owner, m.ws)}}), http.StatusOK)
	expectCode(t, m.member.do(http.MethodPost, m.route+"/"+started.Handoff+"/finish", nil), http.StatusBadRequest, "integration_oauth_state")
	if m.b.pollCount() != 0 || m.connectionOf(m.member) || m.connectionAudits() != 0 {
		t.Fatal("a handoff of a changed integration polled the broker or saved a connection")
	}
}

func TestAPollThatRunsPastTheHandoffsLifetimeSavesNothing(t *testing.T) {
	m := newManagedHTTP(t, nil)
	started := m.start(t, m.member)
	m.b.result = func(string) (oauthbrokerclient.Tokens, error) {
		later := m.e.svc.now().Add(oauthPendingTTL + time.Second)
		m.e.svc.now = func() time.Time { return later }
		return oauthbrokerclient.Tokens{AccessToken: managedAccess, RefreshToken: managedRefresh, TokenType: "Bearer", ExpiresAt: later.Add(time.Hour)}, nil
	}
	expectCode(t, m.member.do(http.MethodPost, m.route+"/"+started.Handoff+"/finish", nil), http.StatusBadRequest, "integration_oauth_state")
	if m.connectionOf(m.member) || m.connectionAudits() != 0 {
		t.Fatal("a handoff saved a connection after its lifetime ended")
	}
}

func TestAFinishThatOutlivedItsHandoffOrGotAnExpiredTokenAsksGoogleForNothing(t *testing.T) {
	cases := map[string]struct {
		result func(m *managedHTTP) (oauthbrokerclient.Tokens, error)
		code   int
		error  string
	}{
		"the handoff expired while the broker answered": {
			result: func(m *managedHTTP) (oauthbrokerclient.Tokens, error) {
				later := m.e.svc.now().Add(oauthPendingTTL + time.Second)
				m.e.svc.now = func() time.Time { return later }
				return oauthbrokerclient.Tokens{AccessToken: managedAccess, RefreshToken: managedRefresh, TokenType: "Bearer", ExpiresAt: later.Add(time.Hour)}, nil
			},
			code:  http.StatusBadRequest,
			error: "integration_oauth_state",
		},
		"the broker returned a token that had expired": {
			result: func(m *managedHTTP) (oauthbrokerclient.Tokens, error) {
				return oauthbrokerclient.Tokens{AccessToken: managedAccess, RefreshToken: managedRefresh, TokenType: "Bearer", ExpiresAt: m.e.svc.now().Add(-time.Minute)}, nil
			},
			code:  http.StatusBadGateway,
			error: "integration_provider_unreachable",
		},
		"the broker returned a token that expires in more than 365 days": {
			result: func(m *managedHTTP) (oauthbrokerclient.Tokens, error) {
				return oauthbrokerclient.Tokens{AccessToken: managedAccess, RefreshToken: managedRefresh, TokenType: "Bearer", ExpiresAt: m.e.svc.now().Add(366 * 24 * time.Hour)}, nil
			},
			code:  http.StatusBadGateway,
			error: "integration_provider_unreachable",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			m := newManagedHTTPWith(t, nil, true)
			started := m.start(t, m.member)
			m.b.result = func(string) (oauthbrokerclient.Tokens, error) { return tc.result(m) }
			expectCode(t, m.member.do(http.MethodPost, m.route+"/"+started.Handoff+"/finish", nil), tc.code, tc.error)
			if m.about.callCount() != 0 {
				t.Fatal("a finish that could not be saved asked Google for the account")
			}
			if m.connectionOf(m.member) || m.connectionAudits() != 0 {
				t.Fatal("a connection or its audit event was written")
			}
		})
	}
}

func TestAHandoffThatExpiresWhileTheAccountIsLookedUpSavesNothing(t *testing.T) {
	m := newManagedHTTPWith(t, nil, true)
	m.about.enter, m.about.hold = make(chan struct{}), make(chan struct{})
	started := m.start(t, m.member)
	done := make(chan int, 1)
	go func() {
		done <- m.member.do(http.MethodPost, m.route+"/"+started.Handoff+"/finish", nil).Code
	}()
	<-m.about.enter
	later := m.e.svc.now().Add(oauthPendingTTL + time.Second)
	m.e.svc.now = func() time.Time { return later }
	close(m.about.hold)
	if code := <-done; code != http.StatusBadRequest {
		t.Fatalf("the finish answered %d", code)
	}
	if m.connectionOf(m.member) || m.connectionAudits() != 0 {
		t.Fatal("a handoff saved a connection after its lifetime ended")
	}
}

func TestATokenThatExpiresWhileTheAccountIsLookedUpSavesNothing(t *testing.T) {
	m := newManagedHTTPWith(t, nil, true)
	m.b.result = func(string) (oauthbrokerclient.Tokens, error) {
		return oauthbrokerclient.Tokens{AccessToken: managedAccess, RefreshToken: managedRefresh, TokenType: "Bearer", ExpiresAt: m.e.svc.now().Add(time.Minute)}, nil
	}
	m.about.enter, m.about.hold = make(chan struct{}), make(chan struct{})
	started := m.start(t, m.member)
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		done <- m.member.do(http.MethodPost, m.route+"/"+started.Handoff+"/finish", nil)
	}()
	<-m.about.enter
	later := m.e.svc.now().Add(2 * time.Minute)
	if !later.Before(m.e.svc.now().Add(oauthPendingTTL)) {
		t.Fatal("the handoff must still have time left")
	}
	m.e.svc.now = func() time.Time { return later }
	close(m.about.hold)
	expectCode(t, <-done, http.StatusBadGateway, "integration_provider_unreachable")
	if m.about.callCount() != 1 {
		t.Fatalf("Google was asked %d times", m.about.callCount())
	}
	if m.connectionOf(m.member) || m.connectionAudits() != 0 {
		t.Fatal("a token that expired during the lookup saved a connection")
	}
}

func TestAHandoffWhoseIntegrationChangedWhileTheBrokerWasPolledSavesNothing(t *testing.T) {
	m := newManagedHTTP(t, nil)
	started := m.start(t, m.member)
	m.b.result = func(string) (oauthbrokerclient.Tokens, error) {
		spaces := []int64{m.e.privateSpace(m.owner, m.ws)}
		var shared int64
		if err := m.e.db.QueryRow(`SELECT space_id FROM integration_spaces WHERE integration_id = ?`, m.id).Scan(&shared); err != nil {
			t.Error(err)
		}
		if rec := m.owner.do(http.MethodPut, wsPath(m.ws, fmt.Sprintf("integrations/%d/spaces", m.id)), map[string]any{"spaces": append(spaces, shared)}); rec.Code != http.StatusOK {
			t.Errorf("change spaces = %d", rec.Code)
		}
		return oauthbrokerclient.Tokens{AccessToken: managedAccess, RefreshToken: managedRefresh, TokenType: "Bearer", ExpiresAt: time.Now().Add(time.Hour)}, nil
	}
	expectCode(t, m.member.do(http.MethodPost, m.route+"/"+started.Handoff+"/finish", nil), http.StatusBadRequest, "integration_oauth_state")
	if m.connectionOf(m.member) || m.connectionAudits() != 0 {
		t.Fatal("a handoff saved a connection after the integration changed")
	}
}
