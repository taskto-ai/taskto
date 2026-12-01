package integrations

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/audit/audittest"
)

var connectionNow = time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)

type tokenServer struct {
	srv   *httptest.Server
	mu    sync.Mutex
	forms []url.Values
	reply func(n int, form url.Values) (int, string)
}

func newTokenServer(t *testing.T) *tokenServer {
	t.Helper()
	ts := &tokenServer{}
	ts.reply = func(n int, _ url.Values) (int, string) {
		return http.StatusOK, fmt.Sprintf(`{"access_token":"access-%d-%s","refresh_token":"refresh-%d-%s","token_type":"Bearer","expires_in":3600}`,
			n, strings.Repeat("n", 6), n, strings.Repeat("r", 6))
	}
	ts.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad", http.StatusBadRequest)
			return
		}
		ts.mu.Lock()
		ts.forms = append(ts.forms, r.PostForm)
		n := len(ts.forms)
		reply := ts.reply
		ts.mu.Unlock()
		status, body := reply(n, r.PostForm)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(ts.srv.Close)
	return ts
}

func (ts *tokenServer) calls() int {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return len(ts.forms)
}

func (ts *tokenServer) form(i int) url.Values {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return ts.forms[i]
}

type reroute struct{ target string }

func (r reroute) RoundTrip(req *http.Request) (*http.Response, error) {
	u, err := url.Parse(r.target)
	if err != nil {
		return nil, err
	}
	out := req.Clone(req.Context())
	out.URL.Scheme, out.URL.Host, out.Host = u.Scheme, u.Host, ""
	return http.DefaultTransport.RoundTrip(out)
}

func routedTo(ts *tokenServer) ClientOption {
	return func(c *Client) { c.http.Transport = reroute{target: ts.srv.URL} }
}

type people struct {
	e           *env
	ts          *tokenServer
	owner       *client
	a, b        *client
	ws          int64
	integration Integration
}

func newPeople(t *testing.T) *people {
	t.Helper()
	useFilesProvider(t)
	ts := newTokenServer(t)
	e := newEnvWith(t, Options{PublicURL: "https://tasks.example.com", Now: func() time.Time { return connectionNow },
		ClientOptions: []ClientOption{routedTo(ts)}})
	owner, ws := e.setup()
	return &people{e: e, ts: ts, owner: owner, ws: ws,
		a: e.invite(owner, ws, "a@example.com", "member"), b: e.invite(owner, ws, "b@example.com", "member"),
		integration: e.create(owner, ws, oauthBody("drive"))}
}

func tokenOf(label string, expiry time.Time) *oauth2.Token {
	return &oauth2.Token{AccessToken: "access-" + label + "-" + strings.Repeat("x", 10), RefreshToken: "refresh-" + label + "-" + strings.Repeat("y", 10),
		TokenType: "Bearer", Expiry: expiry}
}

func (p *people) connectIn(ws, integration int64, user *client, tok *oauth2.Token) int64 {
	p.e.t.Helper()
	var id int64
	err := p.e.store.write(context.Background(), func(tx *sql.Tx) (err error) {
		id, err = p.e.store.saveConnection(context.Background(), tx, ws, integration, user.id, newConnection{
			subject: "subject-" + fmt.Sprint(user.id), label: "person@example.com", scopes: []string{"files.read"}, token: tok})
		return err
	})
	if err != nil {
		p.e.t.Fatalf("saving a connection: %v", err)
	}
	return id
}

func (p *people) connect(user *client, tok *oauth2.Token) int64 {
	p.e.t.Helper()
	return p.connectIn(p.ws, p.integration.ID, user, tok)
}

func (p *people) token(ws, integration int64, user *client) (*oauth2.Token, error) {
	src, err := p.e.svc.TokenFor(context.Background(), ws, integration, user.id)
	if err != nil {
		return nil, err
	}
	return src.Token()
}

func wantCode(t *testing.T, err error, code apierr.Code) {
	t.Helper()
	var ae *apierr.Error
	if !errors.As(err, &ae) || ae.Code != code {
		t.Fatalf("error = %v, want code %s", err, code)
	}
}

func (p *people) state(id int64) string {
	p.e.t.Helper()
	var s string
	if err := p.e.db.QueryRow(`SELECT state FROM integration_connections WHERE id = ?`, id).Scan(&s); err != nil {
		p.e.t.Fatal(err)
	}
	return s
}

func TestATokenIsOnlyForTheOneWhoseConnectionItIs(t *testing.T) {
	p := newPeople(t)
	mine := tokenOf("a", connectionNow.Add(time.Hour))
	p.connect(p.a, mine)

	got, err := p.token(p.ws, p.integration.ID, p.a)
	if err != nil || got.AccessToken != mine.AccessToken {
		t.Fatalf("the owner of the connection got %v, %v", got, err)
	}

	otherWS := p.e.create(p.owner, p.ws, oauthBody("second-drive"))
	_, ws2 := p.e.otherWorkspace(p.owner)
	elsewhere := p.e.create(p.owner, ws2, oauthBody("drive"))
	for name, ask := range map[string]func() (*oauth2.Token, error){
		"another member":                   func() (*oauth2.Token, error) { return p.token(p.ws, p.integration.ID, p.b) },
		"the admin":                        func() (*oauth2.Token, error) { return p.token(p.ws, p.integration.ID, p.owner) },
		"another integration of the owner": func() (*oauth2.Token, error) { return p.token(p.ws, otherWS.ID, p.a) },
		"another workspace's id":           func() (*oauth2.Token, error) { return p.token(ws2, p.integration.ID, p.a) },
		"another workspace's integration":  func() (*oauth2.Token, error) { return p.token(ws2, elsewhere.ID, p.a) },
		"the right integration in another workspace": func() (*oauth2.Token, error) {
			return p.token(ws2, p.integration.ID, p.a)
		},
		"a missing integration": func() (*oauth2.Token, error) { return p.token(p.ws, 0, p.a) },
		"a missing user":        func() (*oauth2.Token, error) { return p.token(p.ws, p.integration.ID, &client{id: 0}) },
	} {
		got, err := ask()
		if got != nil {
			t.Errorf("%s got a token", name)
		}
		var ae *apierr.Error
		if !errors.As(err, &ae) || ae.Code != apierr.CodeIntegrationConnectionNotFound || ae.Status != http.StatusNotFound {
			t.Errorf("%s: error = %v", name, err)
		}
	}
	if n := p.e.count(`SELECT count(*) FROM integration_connections`); n != 1 {
		t.Fatalf("%d connections, want 1", n)
	}
}

func TestAConnectionIsOnlyMadeToAnOAuthIntegrationOfTheWorkspaceByAMember(t *testing.T) {
	p := newPeople(t)
	stripe := p.e.create(p.owner, p.ws, stripeBody("shop"))
	_, ws2 := p.e.otherWorkspace(p.owner)
	disabled := p.e.create(p.owner, p.ws, oauthBody("off"))
	expect(t, p.owner.do(http.MethodPatch, wsPath(p.ws, fmt.Sprintf("integrations/%d", disabled.ID)), map[string]any{"disabled": true}), http.StatusOK)
	stranger := &client{id: 99999}

	for name, try := range map[string]func() error{
		"an integration that isn't OAuth": func() error {
			return p.try(p.ws, stripe.ID, p.a)
		},
		"an integration of another workspace": func() error { return p.try(ws2, p.integration.ID, p.a) },
		"a disabled integration":              func() error { return p.try(p.ws, disabled.ID, p.a) },
		"a person who isn't a member":         func() error { return p.try(p.ws, p.integration.ID, stranger) },
		"a token with no access token": func() error {
			return p.tryWith(p.ws, p.integration.ID, p.a, &oauth2.Token{RefreshToken: "refresh-only-" + strings.Repeat("z", 8)})
		},
	} {
		wantCode(t, try(), apierr.CodeIntegrationConnectionNotFound)
		if n := p.e.count(`SELECT count(*) FROM integration_connections`); n != 0 {
			t.Fatalf("%s: %d connections saved", name, n)
		}
	}
}

func (p *people) try(ws, integration int64, user *client) error {
	return p.tryWith(ws, integration, user, tokenOf("t", connectionNow.Add(time.Hour)))
}

func (p *people) tryWith(ws, integration int64, user *client, tok *oauth2.Token) error {
	return p.e.store.write(context.Background(), func(tx *sql.Tx) error {
		_, err := p.e.store.saveConnection(context.Background(), tx, ws, integration, user.id, newConnection{subject: "s", token: tok})
		return err
	})
}

func TestARefusalTheCallerCancelledAfterTheProviderAnsweredIsStillRecorded(t *testing.T) {
	p := newPeople(t)
	id := p.connect(p.a, tokenOf("a", connectionNow.Add(-time.Minute)))
	p.ts.reply = func(int, url.Values) (int, string) { return http.StatusBadRequest, `{"error":"invalid_grant"}` }
	ctx, cancel := context.WithCancel(context.Background())
	p.e.svc.afterRefresh = cancel
	src, err := p.e.svc.TokenFor(ctx, p.ws, p.integration.ID, p.a.id)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := src.Token(); got != nil || err == nil {
		t.Fatalf("a refused renewal gave %v, %v", got, err)
	}
	p.e.svc.afterRefresh = nil
	if p.state(id) != connectionRefreshFailed {
		t.Fatalf("state = %s, want the refusal recorded though the caller gave up", p.state(id))
	}
	_, err = p.token(p.ws, p.integration.ID, p.a)
	wantCode(t, err, apierr.CodeIntegrationConnectionExpired)
	if p.ts.calls() != 1 {
		t.Fatalf("%d provider calls, want 1: a refused grant was asked again", p.ts.calls())
	}
}

func TestATokenIsSealedAndBoundToItsConnection(t *testing.T) {
	p := newPeople(t)
	ta, tb := tokenOf("a", connectionNow.Add(time.Hour)), tokenOf("b", connectionNow.Add(time.Hour))
	ida, idb := p.connect(p.a, ta), p.connect(p.b, tb)

	for _, plain := range []string{ta.AccessToken, ta.RefreshToken, tb.AccessToken, tb.RefreshToken} {
		if found := (&world{p.e}).tablesHolding(plain); len(found) != 0 {
			t.Fatalf("a token is stored in the clear in %v", found)
		}
	}

	var sealedA []byte
	if err := p.e.db.QueryRow(`SELECT sealed FROM integration_connection_tokens WHERE connection_id = ?`, ida).Scan(&sealedA); err != nil {
		t.Fatal(err)
	}
	if _, err := p.e.db.Exec(`UPDATE integration_connection_tokens SET sealed = ? WHERE connection_id = ?`, sealedA, idb); err != nil {
		t.Fatal(err)
	}
	got, err := p.token(p.ws, p.integration.ID, p.b)
	if got != nil {
		t.Fatalf("a sealed value copied to another person's connection opened: %v", got.AccessToken)
	}
	wantCode(t, err, apierr.CodeIntegrationConnectionExpired)
	if got, err := p.token(p.ws, p.integration.ID, p.a); err != nil || got.AccessToken != ta.AccessToken {
		t.Fatalf("the first person's own connection = %v, %v", got, err)
	}
}

type world struct{ e *env }

func (w *world) tablesHolding(needle string) []string {
	var found []string
	for _, query := range []string{
		`SELECT * FROM integration_connections`,
		`SELECT * FROM integration_connection_tokens`,
		`SELECT * FROM integration_secrets`,
		`SELECT * FROM integrations`,
		`SELECT * FROM audit_events`,
	} {
		table := strings.TrimPrefix(query, "SELECT * FROM ")
		rows, err := w.e.db.Query(query)
		if err != nil {
			w.e.t.Fatal(err)
		}
		cols, _ := rows.Columns()
		for rows.Next() {
			vals := make([]any, len(cols))
			ptrs := make([]any, len(cols))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				w.e.t.Fatal(err)
			}
			for _, v := range vals {
				switch x := v.(type) {
				case string:
					if strings.Contains(x, needle) {
						found = append(found, table)
					}
				case []byte:
					if strings.Contains(string(x), needle) {
						found = append(found, table)
					}
				}
			}
		}
		_ = rows.Close()
	}
	return found
}

func TestEveryPartOfWhatATokenIsBoundToChangesItsSealing(t *testing.T) {
	p := newPeople(t)
	base := sealRef{workspace: 7, id: 11, publicID: strings.Repeat("a", 32)}
	sealed, err := p.e.store.key.Seal([]byte("value"), base.connectionAD(3, 5))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.e.store.key.Open(sealed, base.connectionAD(3, 5)); err != nil {
		t.Fatalf("the same binding doesn't open: %v", err)
	}
	withoutKind := strings.TrimSuffix(string(base.connectionAD(3, 5)), ":"+sealedTokens)
	for name, ad := range map[string][]byte{
		"no kind":       []byte(withoutKind),
		"another kind":  []byte(withoutKind + ":secret"),
		"workspace":     sealRef{workspace: 8, id: 11, publicID: base.publicID}.connectionAD(3, 5),
		"integration":   sealRef{workspace: 7, id: 12, publicID: base.publicID}.connectionAD(3, 5),
		"public id":     sealRef{workspace: 7, id: 11, publicID: strings.Repeat("b", 32)}.connectionAD(3, 5),
		"person":        base.connectionAD(4, 5),
		"connection":    base.connectionAD(3, 6),
		"an api key's":  base.ad(SecretClientSecret),
		"swapped ids":   base.connectionAD(5, 3),
		"the same text": []byte(string(base.connectionAD(3, 5)) + "x"),
	} {
		if _, err := p.e.store.key.Open(sealed, ad); err == nil {
			t.Errorf("a value sealed for one binding opened under another: %s", name)
		}
	}
	for name, ad := range map[string][]byte{"no kind": []byte(withoutKind), "another kind": []byte(withoutKind + ":secret")} {
		other, err := p.e.store.key.Seal([]byte("value"), ad)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := p.e.store.key.Open(other, base.connectionAD(3, 5)); err == nil {
			t.Errorf("a value sealed with %s opened as a connection's tokens", name)
		}
	}
}

func TestATokenThatEndedIsRenewedOnceAndKept(t *testing.T) {
	p := newPeople(t)
	old := tokenOf("old", connectionNow.Add(-time.Minute))
	id := p.connect(p.a, old)
	var before []byte
	if err := p.e.db.QueryRow(`SELECT sealed FROM integration_connection_tokens WHERE connection_id = ?`, id).Scan(&before); err != nil {
		t.Fatal(err)
	}

	source, err := p.e.svc.connectionTokenSource(context.Background(), p.ws, p.integration.ID, p.a.id)
	if err != nil {
		t.Fatal(err)
	}
	got, sealed, err := source.tokenWithSeal()
	if err != nil {
		t.Fatal(err)
	}
	if p.ts.calls() != 1 {
		t.Fatalf("%d refresh calls, want 1", p.ts.calls())
	}
	form := p.ts.form(0)
	if form.Get("grant_type") != "refresh_token" || form.Get("refresh_token") != old.RefreshToken ||
		form.Get("client_id") != oauthClientID || form.Get("client_secret") != oauthClientSecret {
		t.Fatalf("the refresh request = %v", form)
	}
	if got.AccessToken == old.AccessToken || got.AccessToken == "" || !got.Expiry.After(connectionNow) {
		t.Fatalf("the renewed token = %+v", got)
	}

	again, err := p.token(p.ws, p.integration.ID, p.a)
	if err != nil || again.AccessToken != got.AccessToken || p.ts.calls() != 1 {
		t.Fatalf("the renewed token wasn't kept: %v, %v, %d calls", again, err, p.ts.calls())
	}
	var after []byte
	if err := p.e.db.QueryRow(`SELECT sealed FROM integration_connection_tokens WHERE connection_id = ?`, id).Scan(&after); err != nil {
		t.Fatal(err)
	}
	if string(sealed) != string(after) {
		t.Fatal("the token source did not return the renewed credential revision")
	}
	if string(before) == string(after) {
		t.Fatal("the renewed tokens were not stored")
	}
	if found := (&world{p.e}).tablesHolding(got.AccessToken); len(found) != 0 {
		t.Fatalf("the renewed token is stored in the clear in %v", found)
	}

	p.ts.reply = func(int, url.Values) (int, string) {
		return http.StatusOK, `{"access_token":"access-next-` + strings.Repeat("k", 8) + `","token_type":"Bearer","expires_in":60}`
	}
	moved := connectionNow.Add(2 * time.Hour)
	p.e.svc.now = func() time.Time { return moved }
	next, err := p.token(p.ws, p.integration.ID, p.a)
	if err != nil || !strings.HasPrefix(next.AccessToken, "access-next-") {
		t.Fatalf("second renewal = %v, %v", next, err)
	}
	if p.ts.form(1).Get("refresh_token") != got.RefreshToken {
		t.Fatalf("the second renewal didn't use the rotated refresh token: %v", p.ts.form(1))
	}
	if next.RefreshToken != got.RefreshToken {
		t.Fatalf("a renewal with no new refresh token lost the old one: %q", next.RefreshToken)
	}
}

func TestARefreshTheProviderRefusesEndsTheConnectionUntilTheyConnectAgain(t *testing.T) {
	p := newPeople(t)
	id := p.connect(p.a, tokenOf("a", connectionNow.Add(-time.Minute)))
	p.ts.reply = func(int, url.Values) (int, string) { return http.StatusBadRequest, `{"error":"invalid_grant"}` }

	got, err := p.token(p.ws, p.integration.ID, p.a)
	if got != nil {
		t.Fatal("a token came back for a refused refresh")
	}
	wantCode(t, err, apierr.CodeIntegrationConnectionExpired)
	if p.state(id) != connectionRefreshFailed {
		t.Fatalf("state = %s", p.state(id))
	}
	if _, err := p.token(p.ws, p.integration.ID, p.a); err == nil || p.ts.calls() != 1 {
		t.Fatalf("a connection the provider refused was asked again: %v, %d calls", err, p.ts.calls())
	}

	again := p.connect(p.a, tokenOf("again", connectionNow.Add(time.Hour)))
	if again != id || p.state(id) != connectionActive {
		t.Fatalf("connecting again made %d (was %d) in state %s", again, id, p.state(id))
	}
	if got, err := p.token(p.ws, p.integration.ID, p.a); err != nil || !strings.HasPrefix(got.AccessToken, "access-again-") {
		t.Fatalf("after connecting again = %v, %v", got, err)
	}
}

func TestAnAccessTokenThatEndedWithNoRefreshTokenEndsTheConnection(t *testing.T) {
	p := newPeople(t)
	tok := tokenOf("a", connectionNow.Add(-time.Minute))
	tok.RefreshToken = ""
	id := p.connect(p.a, tok)
	_, err := p.token(p.ws, p.integration.ID, p.a)
	wantCode(t, err, apierr.CodeIntegrationConnectionExpired)
	if p.state(id) != connectionRefreshFailed || p.ts.calls() != 0 {
		t.Fatalf("state %s, %d calls", p.state(id), p.ts.calls())
	}
}

func TestAProviderFailureNeverCarriesATokenAndKeepsTheConnection(t *testing.T) {
	p := newPeople(t)
	old := tokenOf("a", connectionNow.Add(-time.Minute))
	id := p.connect(p.a, old)
	leaky := func(status int) func(int, url.Values) (int, string) {
		return func(_ int, form url.Values) (int, string) {
			return status, `{"error":"server_error","error_description":"` + form.Get("refresh_token") + ` ` + form.Get("client_secret") + `"}`
		}
	}
	for name, status := range map[string]int{"a refusal": http.StatusBadRequest, "an outage": http.StatusBadGateway} {
		p.ts.reply = leaky(status)
		_, err := p.token(p.ws, p.integration.ID, p.a)
		if err == nil {
			t.Fatalf("%s: no error", name)
		}
		for _, secret := range []string{old.RefreshToken, old.AccessToken, oauthClientSecret} {
			if strings.Contains(err.Error(), secret) || strings.Contains(fmt.Sprintf("%v %+v %#v", err, err, err), secret) {
				t.Fatalf("%s: the error carries a secret: %v", name, err)
			}
		}
		if p.state(id) != connectionActive {
			t.Fatalf("%s: a failure that isn't the grant's ended the connection", name)
		}
	}
	p.ts.srv.Close()
	_, err := p.token(p.ws, p.integration.ID, p.a)
	wantCode(t, err, apierr.CodeIntegrationProviderUnreachable)
	if p.state(id) != connectionActive {
		t.Fatal("an unreachable provider ended the connection")
	}
	if strings.Contains(p.e.logs.String(), old.RefreshToken) || strings.Contains(p.e.logs.String(), oauthClientSecret) {
		t.Fatalf("a secret reached the log: %s", p.e.logs.String())
	}
}

func goroutinesWaitingForALock() int {
	buf := make([]byte, 1<<20)
	buf = buf[:runtime.Stack(buf, true)]
	return strings.Count(string(buf), "(*connectionLocks).lock(")
}

func TestOnePersonsExpiredTokenIsRenewedOnceWhenManyAskAtTheSameTime(t *testing.T) {
	p := newPeople(t)
	p.connect(p.a, tokenOf("a", connectionNow.Add(-time.Minute)))
	const askers = 12
	release := make(chan struct{})
	reply := p.ts.reply
	p.ts.reply = func(n int, form url.Values) (int, string) {
		if n == 1 {
			<-release
		}
		return reply(n, form)
	}
	var wg sync.WaitGroup
	seen := make(chan string, askers)
	for range askers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := p.token(p.ws, p.integration.ID, p.a)
			if err != nil {
				seen <- "error: " + err.Error()
				return
			}
			seen <- got.AccessToken
		}()
	}
	deadline := time.Now().Add(30 * time.Second)
	for {
		calls, waiting := p.ts.calls(), goroutinesWaitingForALock()
		if calls >= 2 || (calls == 1 && waiting == askers-1) {
			break
		}
		if time.Now().After(deadline) {
			close(release)
			wg.Wait()
			t.Fatalf("%d askers waiting and %d provider calls after 30s", waiting, calls)
		}
		time.Sleep(time.Millisecond)
	}
	close(release)
	wg.Wait()
	close(seen)
	if p.ts.calls() != 1 {
		t.Fatalf("%d refresh calls for twelve askers, want 1", p.ts.calls())
	}
	first := ""
	for got := range seen {
		if first == "" {
			first = got
		}
		if got != first || strings.HasPrefix(got, "error") {
			t.Fatalf("askers got different answers: %q and %q", first, got)
		}
	}
}

func TestAWaitForARenewalEndsWithTheCallersContext(t *testing.T) {
	p := newPeople(t)
	id := p.connect(p.a, tokenOf("a", connectionNow.Add(-time.Minute)))
	unlock, err := p.e.svc.connLocks.lock(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	defer unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	src, err := p.e.svc.TokenFor(ctx, p.ws, p.integration.ID, p.a.id)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := src.Token(); done <- err }()
	select {
	case err := <-done:
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("error = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the wait for another renewal ignored the context")
	}
	if p.ts.calls() != 0 {
		t.Fatal("a renewal ran without its lock")
	}
}

func TestARenewalDoesNotWriteOverAConnectionThatChangedWhileItRan(t *testing.T) {
	cases := map[string]func(p *people, id int64){
		"removed": func(p *people, id int64) {
			if _, err := p.e.db.Exec(`DELETE FROM integration_connections WHERE id = ?`, id); err != nil {
				p.e.t.Fatal(err)
			}
		},
		"connected again": func(p *people, id int64) {
			p.connect(p.a, tokenOf("fresh", connectionNow.Add(time.Hour)))
		},
		"the client's secret changed": func(p *people, _ int64) {
			expect(p.e.t, p.owner.do(http.MethodPatch, wsPath(p.ws, fmt.Sprintf("integrations/%d", p.integration.ID)),
				map[string]any{"secrets": map[string]string{SecretClientSecret: oauthOtherSecret}}), http.StatusOK)
		},
		"the person left the workspace": func(p *people, _ int64) {
			if _, err := p.e.db.Exec(`DELETE FROM memberships WHERE user_id = ? AND workspace_id = ?`, p.a.id, p.ws); err != nil {
				p.e.t.Fatal(err)
			}
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			p := newPeople(t)
			id := p.connect(p.a, tokenOf("old", connectionNow.Add(-time.Minute)))
			p.e.svc.afterRefresh = func() { change(p, id) }
			src, err := p.e.svc.TokenFor(context.Background(), p.ws, p.integration.ID, p.a.id)
			if err != nil {
				t.Fatal(err)
			}
			got, err := src.Token()
			if got != nil {
				t.Fatal("a token was handed out after the connection changed")
			}
			wantCode(t, err, apierr.CodeIntegrationConnectionNotFound)
			p.e.svc.afterRefresh = nil
			if name == "connected again" {
				kept, err := p.token(p.ws, p.integration.ID, p.a)
				if err != nil || !strings.HasPrefix(kept.AccessToken, "access-fresh-") {
					t.Fatalf("the new connection's tokens were overwritten: %v, %v", kept, err)
				}
				return
			}
			if n := p.e.count(`SELECT count(*) FROM integration_connection_tokens`); n != 0 {
				t.Fatalf("%d token rows left", n)
			}
		})
	}
}

func TestARefusalMarkedWhileTheConnectionWasMadeAgainDoesNotEndTheNewOne(t *testing.T) {
	p := newPeople(t)
	id := p.connect(p.a, tokenOf("old", connectionNow.Add(-time.Minute)))
	p.ts.reply = func(int, url.Values) (int, string) {
		p.connect(p.a, tokenOf("fresh", connectionNow.Add(time.Hour)))
		return http.StatusBadRequest, `{"error":"invalid_grant"}`
	}
	_, err := p.token(p.ws, p.integration.ID, p.a)
	wantCode(t, err, apierr.CodeIntegrationConnectionExpired)
	if p.state(id) != connectionActive {
		t.Fatal("the refusal of the old refresh token ended the connection made after it")
	}
	if got, err := p.token(p.ws, p.integration.ID, p.a); err != nil || !strings.HasPrefix(got.AccessToken, "access-fresh-") {
		t.Fatalf("the new connection = %v, %v", got, err)
	}
}

func TestAConnectionEndsWithTheAccessThatMadeItPossible(t *testing.T) {
	p := newPeople(t)
	want := func(t *testing.T, ok bool, step string) {
		t.Helper()
		got, err := p.token(p.ws, p.integration.ID, p.a)
		if ok && (err != nil || got == nil) {
			t.Fatalf("%s: %v", step, err)
		}
		if !ok {
			wantCode(t, err, apierr.CodeIntegrationConnectionNotFound)
		}
	}
	p.connect(p.a, tokenOf("a", connectionNow.Add(time.Hour)))
	one := wsPath(p.ws, fmt.Sprintf("integrations/%d", p.integration.ID))

	expect(t, p.owner.do(http.MethodPatch, one, map[string]any{"disabled": true}), http.StatusOK)
	want(t, false, "a disabled integration")
	expect(t, p.owner.do(http.MethodPatch, one, map[string]any{"disabled": false}), http.StatusOK)
	want(t, true, "an enabled integration")

	if _, err := p.e.db.Exec(`UPDATE users SET disabled_at = ? WHERE id = ?`, "2026-11-29T00:00:00.000Z", p.a.id); err != nil {
		t.Fatal(err)
	}
	want(t, false, "a disabled account")
	if _, err := p.e.db.Exec(`UPDATE users SET disabled_at = NULL WHERE id = ?`, p.a.id); err != nil {
		t.Fatal(err)
	}
	want(t, true, "an enabled account")

	if _, err := p.e.db.Exec(`DELETE FROM memberships WHERE user_id = ? AND workspace_id = ?`, p.a.id, p.ws); err != nil {
		t.Fatal(err)
	}
	want(t, false, "a person who left")
	if n := p.e.count(`SELECT count(*) FROM integration_connections`); n != 0 {
		t.Fatalf("%d connections of a person who left the workspace remain", n)
	}
}

func TestLeavingOneWorkspaceKeepsTheConnectionsInAnother(t *testing.T) {
	p := newPeople(t)
	_, ws2 := p.e.otherWorkspace(p.owner)
	elsewhere := p.e.create(p.owner, ws2, oauthBody("drive"))
	for _, user := range []*client{p.a, p.b} {
		if _, err := p.e.db.Exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, ws2, user.id); err != nil {
			t.Fatal(err)
		}
	}
	p.connect(p.a, tokenOf("a1", connectionNow.Add(time.Hour)))
	p.connectIn(ws2, elsewhere.ID, p.a, tokenOf("a2", connectionNow.Add(time.Hour)))
	p.connect(p.b, tokenOf("b1", connectionNow.Add(time.Hour)))

	if _, err := p.e.db.Exec(`DELETE FROM memberships WHERE user_id = ? AND workspace_id = ?`, p.a.id, p.ws); err != nil {
		t.Fatal(err)
	}
	if n := p.e.count(`SELECT count(*) FROM integration_connections WHERE user_id = ? AND integration_id = ?`, p.a.id, p.integration.ID); n != 0 {
		t.Fatalf("%d connections in the workspace they left", n)
	}
	if got, err := p.token(ws2, elsewhere.ID, p.a); err != nil || !strings.HasPrefix(got.AccessToken, "access-a2-") {
		t.Fatalf("the connection in the other workspace = %v, %v", got, err)
	}
	if got, err := p.token(p.ws, p.integration.ID, p.b); err != nil || !strings.HasPrefix(got.AccessToken, "access-b1-") {
		t.Fatalf("another person's connection = %v, %v", got, err)
	}
}

func TestChangingTheClientEndsEveryonesConnectionsAndSaysHowMany(t *testing.T) {
	changes := map[string]map[string]any{
		"the client id":     {"settings": map[string]string{SettingClientID: "other-client-id"}},
		"the client secret": {"secrets": map[string]string{SecretClientSecret: oauthOtherSecret}},
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			p := newPeople(t)
			other := p.e.create(p.owner, p.ws, oauthBody("kept"))
			p.connect(p.a, tokenOf("a", connectionNow.Add(time.Hour)))
			p.connect(p.b, tokenOf("b", connectionNow.Add(time.Hour)))
			p.connectIn(p.ws, other.ID, p.a, tokenOf("a-other", connectionNow.Add(time.Hour)))
			one := wsPath(p.ws, fmt.Sprintf("integrations/%d", p.integration.ID))

			expect(t, p.owner.do(http.MethodPatch, one, map[string]any{"display_name": "Renamed"}), http.StatusOK)
			if n := p.e.count(`SELECT count(*) FROM integration_connections WHERE integration_id = ?`, p.integration.ID); n != 2 {
				t.Fatalf("a change of the name ended connections: %d left", n)
			}

			expect(t, p.owner.do(http.MethodPatch, one, change), http.StatusOK)

			if n := p.e.count(`SELECT count(*) FROM integration_connections WHERE integration_id = ?`, p.integration.ID); n != 0 {
				t.Fatalf("%d connections made with the old client remain", n)
			}
			if n := p.e.count(`SELECT count(*) FROM integration_connection_tokens t JOIN integration_connections c ON c.id = t.connection_id
				WHERE c.integration_id = ?`, p.integration.ID); n != 0 {
				t.Fatalf("%d token rows remain", n)
			}
			if got, err := p.token(p.ws, other.ID, p.a); err != nil || !strings.HasPrefix(got.AccessToken, "access-a-other-") {
				t.Fatalf("another integration's connection = %v, %v", got, err)
			}
			wantCode(t, func() error { _, err := p.token(p.ws, p.integration.ID, p.a); return err }(), apierr.CodeIntegrationConnectionNotFound)

			var counted []float64
			for _, ev := range p.e.events(p.ws, audit.IntegrationUpdated) {
				if n, _ := ev.Details["connections_removed"].(float64); n > 0 {
					counted = append(counted, n)
				}
			}
			if len(counted) != 1 || counted[0] != 2 {
				t.Fatalf("the audit rows say %v connections were removed, want [2]", counted)
			}
			audittest.NoSecrets(t, p.e.db, map[string]string{"client secret": oauthClientSecret, "new client secret": oauthOtherSecret})
		})
	}
}

type tenantTestProvider struct{ filesTestProvider }

func (tenantTestProvider) Hosts(settings map[string]string) []string {
	if settings["region"] == "us" {
		return []string{"login.eu.files.test", "login.us.files.test"}
	}
	return []string{"login.eu.files.test"}
}

func TestChangingWhereTheProviderIsReachedEndsTheConnections(t *testing.T) {
	useProviders(t, tenantTestProvider{filesTestProvider{id: "files_tenant"}})
	p := newPeople(t)
	body := oauthBody("tenant")
	body["provider"] = "files_tenant"
	in := p.e.create(p.owner, p.ws, body)
	p.connectIn(p.ws, in.ID, p.a, tokenOf("a", connectionNow.Add(time.Hour)))
	one := wsPath(p.ws, fmt.Sprintf("integrations/%d", in.ID))

	expect(t, p.owner.do(http.MethodPatch, one, map[string]any{
		"settings": map[string]string{SettingClientID: oauthClientID}}), http.StatusOK)
	if n := p.e.count(`SELECT count(*) FROM integration_connections WHERE integration_id = ?`, in.ID); n != 1 {
		t.Fatalf("a settings change that moved nothing ended connections: %d left", n)
	}
	expect(t, p.owner.do(http.MethodPatch, one, map[string]any{
		"settings": map[string]string{SettingClientID: oauthClientID, "region": "us"}}), http.StatusOK)
	if n := p.e.count(`SELECT count(*) FROM integration_connections WHERE integration_id = ?`, in.ID); n != 0 {
		t.Fatalf("%d connections remain after the provider's hosts changed", n)
	}
}

func TestAnUpdateThatKeepsTheClientKeepsTheConnections(t *testing.T) {
	p := newPeople(t)
	p.connect(p.a, tokenOf("a", connectionNow.Add(time.Hour)))
	one := wsPath(p.ws, fmt.Sprintf("integrations/%d", p.integration.ID))
	expect(t, p.owner.do(http.MethodPatch, one, map[string]any{
		"settings": map[string]string{SettingClientID: oauthClientID, "region": "eu"}}), http.StatusOK)
	expect(t, p.owner.do(http.MethodPatch, one, map[string]any{"disabled": true}), http.StatusOK)
	expect(t, p.owner.do(http.MethodPatch, one, map[string]any{"disabled": false}), http.StatusOK)
	if n := p.e.count(`SELECT count(*) FROM integration_connections`); n != 1 {
		t.Fatalf("%d connections left, want 1", n)
	}
	if _, err := p.token(p.ws, p.integration.ID, p.a); err != nil {
		t.Fatal(err)
	}
}

func TestRemovingTheIntegrationRemovesTheConnectionsAndNoTokenIsInAnyReply(t *testing.T) {
	p := newPeople(t)
	ta := tokenOf("a", connectionNow.Add(time.Hour))
	p.connect(p.a, ta)
	one := wsPath(p.ws, fmt.Sprintf("integrations/%d", p.integration.ID))

	expect(t, p.owner.do(http.MethodGet, wsPath(p.ws, "integrations"), nil), http.StatusOK)
	expect(t, p.owner.do(http.MethodGet, one, nil), http.StatusOK)
	expect(t, p.owner.do(http.MethodPatch, one, map[string]any{"display_name": "Renamed"}), http.StatusOK)
	for _, secret := range []string{ta.AccessToken, ta.RefreshToken, "person@example.com", "subject-"} {
		if strings.Contains(p.e.bodies.String(), secret) {
			t.Fatalf("a reply to an admin carries %q", secret)
		}
	}

	expect(t, p.owner.do(http.MethodDelete, one, nil), http.StatusNoContent)
	if n := p.e.count(`SELECT count(*) FROM integration_connections`) + p.e.count(`SELECT count(*) FROM integration_connection_tokens`); n != 0 {
		t.Fatalf("%d connection rows survive the removal of the integration", n)
	}
	audittest.NoSecrets(t, p.e.db, map[string]string{"access token": ta.AccessToken, "refresh token": ta.RefreshToken, "account label": "person@example.com"})
}

func TestARenewalThatTheCallerCancelledAfterTheProviderAnsweredIsStillStored(t *testing.T) {
	p := newPeople(t)
	p.connect(p.a, tokenOf("old", connectionNow.Add(-time.Minute)))
	ctx, cancel := context.WithCancel(context.Background())
	p.e.svc.afterRefresh = cancel
	src, err := p.e.svc.TokenFor(ctx, p.ws, p.integration.ID, p.a.id)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := src.Token(); got != nil || !errors.Is(err, context.Canceled) {
		t.Fatalf("a caller that gave up got %v, %v", got, err)
	}
	p.e.svc.afterRefresh = nil
	kept, err := p.token(p.ws, p.integration.ID, p.a)
	if err != nil || !strings.HasPrefix(kept.AccessToken, "access-1-") || p.ts.calls() != 1 {
		t.Fatalf("the rotated tokens were lost: %v, %v, %d calls", kept, err, p.ts.calls())
	}
}

func TestATokenAboutToEndIsRenewedBeforeItDoes(t *testing.T) {
	p := newPeople(t)
	soon := tokenOf("soon", connectionNow.Add(tokenSkew/2))
	p.connect(p.a, soon)
	got, err := p.token(p.ws, p.integration.ID, p.a)
	if err != nil || got.AccessToken == soon.AccessToken || p.ts.calls() != 1 {
		t.Fatalf("token = %v, %v, %d calls", got, err, p.ts.calls())
	}
	p.connect(p.b, tokenOf("later", connectionNow.Add(2*tokenSkew)))
	if got, err := p.token(p.ws, p.integration.ID, p.b); err != nil || !strings.HasPrefix(got.AccessToken, "access-later-") || p.ts.calls() != 1 {
		t.Fatalf("a token that still has time was renewed: %v, %v, %d calls", got, err, p.ts.calls())
	}
}

func TestATokenSourceBelongsToTheConnectionItWasMadeFor(t *testing.T) {
	p := newPeople(t)
	id := p.connect(p.a, tokenOf("first", connectionNow.Add(time.Hour)))
	src, err := p.e.svc.TokenFor(context.Background(), p.ws, p.integration.ID, p.a.id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.e.db.Exec(`DELETE FROM integration_connections WHERE id = ?`, id); err != nil {
		t.Fatal(err)
	}
	if again := p.connect(p.a, tokenOf("second", connectionNow.Add(time.Hour))); again == id {
		t.Fatalf("a connection id was given twice: %d", id)
	}
	got, err := src.Token()
	if got != nil {
		t.Fatalf("a source made for a removed connection gave %v", got.AccessToken)
	}
	wantCode(t, err, apierr.CodeIntegrationConnectionNotFound)
}

func TestAConnectionOfSomeoneWhoLeftIsRefusedEvenIfNothingRemovedIt(t *testing.T) {
	p := newPeople(t)
	p.connect(p.a, tokenOf("a", connectionNow.Add(time.Hour)))
	if _, err := p.e.db.Exec(`DROP TRIGGER memberships_drop_connections`); err != nil {
		t.Fatal(err)
	}
	if _, err := p.e.db.Exec(`DELETE FROM memberships WHERE user_id = ? AND workspace_id = ?`, p.a.id, p.ws); err != nil {
		t.Fatal(err)
	}
	if n := p.e.count(`SELECT count(*) FROM integration_connections`); n != 1 {
		t.Fatalf("fixture: %d connections", n)
	}
	got, err := p.token(p.ws, p.integration.ID, p.a)
	if got != nil {
		t.Fatalf("a token for a person who isn't a member: %v", got.AccessToken)
	}
	wantCode(t, err, apierr.CodeIntegrationConnectionNotFound)
}

func TestARenewalThatEndsAfterTheIntegrationOrTheAccountWasDisabledHandsOutNothingAndKeepsTheRotatedTokens(t *testing.T) {
	cases := map[string][2]string{
		"the integration was disabled": {`UPDATE integrations SET disabled_at = '2026-11-29T00:00:00.000Z' WHERE id = ?`,
			`UPDATE integrations SET disabled_at = NULL WHERE id = ?`},
		"the account was disabled": {`UPDATE users SET disabled_at = '2026-11-29T00:00:00.000Z' WHERE id = ?`,
			`UPDATE users SET disabled_at = NULL WHERE id = ?`},
	}
	for name, sql := range cases {
		t.Run(name, func(t *testing.T) {
			p := newPeople(t)
			p.connect(p.a, tokenOf("old", connectionNow.Add(-time.Minute)))
			target := p.integration.ID
			if strings.Contains(sql[0], "users") {
				target = p.a.id
			}
			p.e.svc.afterRefresh = func() {
				if _, err := p.e.db.Exec(sql[0], target); err != nil {
					t.Error(err)
				}
			}
			got, err := p.token(p.ws, p.integration.ID, p.a)
			if got != nil {
				t.Fatalf("a token was handed out after %s: %v", name, got.AccessToken)
			}
			wantCode(t, err, apierr.CodeIntegrationConnectionNotFound)

			p.e.svc.afterRefresh = nil
			if _, err := p.e.db.Exec(sql[1], target); err != nil {
				t.Fatal(err)
			}
			kept, err := p.token(p.ws, p.integration.ID, p.a)
			if err != nil || !strings.HasPrefix(kept.AccessToken, "access-1-") || p.ts.calls() != 1 {
				t.Fatalf("the rotated tokens were lost: %v, %v, %d calls", kept, err, p.ts.calls())
			}
		})
	}
}
