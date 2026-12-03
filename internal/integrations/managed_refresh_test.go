package integrations

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"taskto.ai/taskto/internal/oauthbrokerclient"
)

const testBrokerOrigin = "https://broker.example.test"

func (f *fakeManagedRefresher) Origin() string { return testBrokerOrigin }

type fakeManagedRefresher struct {
	mu    sync.Mutex
	sent  []string
	reply func(call int, token string) (oauthbrokerclient.Tokens, error)
}

func (f *fakeManagedRefresher) Refresh(_ context.Context, token string) (oauthbrokerclient.Tokens, error) {
	f.mu.Lock()
	f.sent = append(f.sent, token)
	n := len(f.sent)
	f.mu.Unlock()
	return f.reply(n, token)
}

func (f *fakeManagedRefresher) tokensSent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.sent...)
}

func (e *env) saveManaged(a connectActor, refresh string, expiry time.Time) {
	e.t.Helper()
	err := e.store.write(context.Background(), func(tx *sql.Tx) error {
		_, err := e.store.saveConnection(context.Background(), tx, a.workspace, a.integration, a.user, newConnection{
			subject: "managed", managed: true, broker: testBrokerOrigin, scopes: []string{driveScope},
			token: &oauth2.Token{AccessToken: "old-access-" + refresh, RefreshToken: refresh, TokenType: "Bearer", Expiry: expiry},
		})
		return err
	})
	if err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) managedToken(a connectActor) (*oauth2.Token, error) {
	src, err := e.svc.TokenFor(context.Background(), a.workspace, a.integration, a.user)
	if err != nil {
		return nil, err
	}
	return src.Token()
}

func (e *env) heldBy(a connectActor) sealedToken {
	e.t.Helper()
	c, err := e.store.connectionOf(context.Background(), e.db, a.workspace, a.integration, a.user)
	if err != nil {
		e.t.Fatal(err)
	}
	held, err := e.store.openTokens(c, a.user)
	if err != nil {
		e.t.Fatal(err)
	}
	return held
}

func (e *env) connectionState(a connectActor) string {
	e.t.Helper()
	var state string
	if err := e.db.QueryRow(`SELECT state FROM integration_connections WHERE integration_id = ? AND user_id = ?`, a.integration, a.user).Scan(&state); err != nil {
		e.t.Fatal(err)
	}
	return state
}

func renewed(e *env, access, refresh string, lifetime time.Duration) oauthbrokerclient.Tokens {
	return oauthbrokerclient.Tokens{AccessToken: access, RefreshToken: refresh, TokenType: "Bearer", ExpiresAt: e.svc.now().Add(lifetime)}
}

func TestManagedConnectionRefreshesThroughTheBroker(t *testing.T) {
	e, a := managedFixture(t)
	var answered oauthbrokerclient.Tokens
	b := &fakeManagedRefresher{reply: func(int, string) (oauthbrokerclient.Tokens, error) {
		answered = renewed(e, "renewed-access", "held-refresh", time.Hour)
		return answered, nil
	}}
	e.svc.managedRefresher = b
	e.saveManaged(a, "held-refresh", e.svc.now().Add(tokenSkew/2))
	before := e.count(`SELECT count(*) FROM integration_connections`)

	tok, err := e.managedToken(a)
	if err != nil || tok.AccessToken != "renewed-access" || tok.RefreshToken != "held-refresh" {
		t.Fatalf("token: %v", err)
	}
	if got := b.tokensSent(); len(got) != 1 || got[0] != "held-refresh" {
		t.Fatalf("broker was called %d times", len(got))
	}
	held := e.heldBy(a)
	if !held.Managed || held.Refresh != "held-refresh" || held.Access != "renewed-access" {
		t.Fatal("renewed credential lost its managed mark or refresh token")
	}
	c, _ := e.store.connectionOf(context.Background(), e.db, a.workspace, a.integration, a.user)
	if bytes.Contains(c.sealed, []byte("renewed-access")) || bytes.Contains(c.sealed, []byte("held-refresh")) {
		t.Fatal("plaintext credential")
	}
	if want := e.store.stamp(answered.ExpiresAt); c.expires != want {
		t.Fatalf("expiry %q, want %q", c.expires, want)
	}
	var scopes string
	if err := e.db.QueryRow(`SELECT scopes FROM integration_connections WHERE id = ?`, c.id).Scan(&scopes); err != nil || !strings.Contains(scopes, driveScope) {
		t.Fatalf("scopes changed: %q %v", scopes, err)
	}
	if e.count(`SELECT count(*) FROM integration_connections`) != before {
		t.Fatal("a connection was added")
	}
	if _, err := e.managedToken(a); err != nil || len(b.tokensSent()) != 1 {
		t.Fatal("a fresh token called the broker again")
	}
}

func TestManagedRefreshKeepsTheOldRefreshTokenWhenNoneComesBack(t *testing.T) {
	e, a := managedFixture(t)
	e.svc.managedRefresher = &fakeManagedRefresher{reply: func(int, string) (oauthbrokerclient.Tokens, error) {
		tokens := renewed(e, "renewed-access", "", time.Hour)
		return tokens, nil
	}}
	e.saveManaged(a, "held-refresh", e.svc.now().Add(tokenSkew/2))
	if _, err := e.managedToken(a); err != nil {
		t.Fatal(err)
	}
	if held := e.heldBy(a); held.Refresh != "held-refresh" || !held.Managed {
		t.Fatal("refresh token lost")
	}
}

func TestManagedRefreshStoresARotatedRefreshToken(t *testing.T) {
	e, a := managedFixture(t)
	b := &fakeManagedRefresher{reply: func(int, string) (oauthbrokerclient.Tokens, error) {
		return renewed(e, "renewed-access", "rotated-refresh", time.Hour), nil
	}}
	e.svc.managedRefresher = b
	e.saveManaged(a, "held-refresh", e.svc.now().Add(tokenSkew/2))
	if _, err := e.managedToken(a); err != nil {
		t.Fatal(err)
	}
	if held := e.heldBy(a); held.Refresh != "rotated-refresh" {
		t.Fatal("rotated refresh token not stored")
	}
}

func TestManagedRefreshWithoutABrokerKeepsTheConnectionExpired(t *testing.T) {
	e, a := managedFixture(t)
	e.saveManaged(a, "held-refresh", e.svc.now().Add(tokenSkew/2))
	if _, err := e.managedToken(a); !errors.Is(err, errConnectionExpired) {
		t.Fatal(err)
	}
	if e.connectionState(a) != connectionActive {
		t.Fatal("connection changed state")
	}
}

func TestManagedRefreshRefusedGrantMarksTheConnectionForReconnect(t *testing.T) {
	e, a := managedFixture(t)
	b := &fakeManagedRefresher{reply: func(int, string) (oauthbrokerclient.Tokens, error) {
		return oauthbrokerclient.Tokens{}, oauthbrokerclient.ErrGrantRefused
	}}
	e.svc.managedRefresher = b
	e.saveManaged(a, "held-refresh", e.svc.now().Add(tokenSkew/2))
	if _, err := e.managedToken(a); !errors.Is(err, errConnectionExpired) {
		t.Fatal(err)
	}
	if e.connectionState(a) != connectionRefreshFailed {
		t.Fatal("refused grant did not mark the connection")
	}
	if _, err := e.managedToken(a); !errors.Is(err, errConnectionExpired) || len(b.tokensSent()) != 1 {
		t.Fatal("a refused grant was tried again")
	}
	e.saveManaged(a, "second-refresh", e.svc.now().Add(time.Hour))
	if e.connectionState(a) != connectionActive {
		t.Fatal("reconnecting did not restore the connection")
	}
}

func TestManagedRefreshOutagesAreRetryableAndLeaveTheConnectionActive(t *testing.T) {
	for name, brokerErr := range map[string]error{
		"unavailable":  oauthbrokerclient.ErrUnavailable,
		"rate limited": oauthbrokerclient.ErrRateLimited,
		"unknown":      errors.New("private " + "detail"),
	} {
		t.Run(name, func(t *testing.T) {
			e, a := managedFixture(t)
			fail := true
			b := &fakeManagedRefresher{reply: func(int, string) (oauthbrokerclient.Tokens, error) {
				if fail {
					return oauthbrokerclient.Tokens{}, brokerErr
				}
				return renewed(e, "renewed-access", "held-refresh", time.Hour), nil
			}}
			e.svc.managedRefresher = b
			e.saveManaged(a, "held-refresh", e.svc.now().Add(tokenSkew/2))
			before := e.heldBy(a)
			_, err := e.managedToken(a)
			if !errors.Is(err, errConnectionUnreachable) || strings.Contains(err.Error(), "private") {
				t.Fatalf("error is the unreachable error: %v, carries provider text: %v", errors.Is(err, errConnectionUnreachable), err != nil && strings.Contains(err.Error(), "private"))
			}
			if e.connectionState(a) != connectionActive || e.heldBy(a) != before {
				t.Fatal("an outage changed the connection")
			}
			fail = false
			if tok, err := e.managedToken(a); err != nil || tok.AccessToken != "renewed-access" {
				t.Fatalf("retry: %v", err)
			}
		})
	}
}

func TestManagedRefreshRefusesAnImplausibleExpiry(t *testing.T) {
	for name, lifetime := range map[string]time.Duration{
		"already past": -time.Minute,
		"now":          0,
		"too far":      366 * 24 * time.Hour,
	} {
		t.Run(name, func(t *testing.T) {
			e, a := managedFixture(t)
			e.svc.managedRefresher = &fakeManagedRefresher{reply: func(int, string) (oauthbrokerclient.Tokens, error) {
				return renewed(e, "renewed-access", "held-refresh", lifetime), nil
			}}
			e.saveManaged(a, "held-refresh", e.svc.now().Add(tokenSkew/2))
			before := e.heldBy(a)
			if _, err := e.managedToken(a); !errors.Is(err, errConnectionRefused) {
				t.Fatal(err)
			}
			if e.heldBy(a) != before || e.connectionState(a) != connectionActive {
				t.Fatal("an implausible expiry was saved")
			}
		})
	}
}

func TestConcurrentManagedRefreshesMakeOneBrokerCall(t *testing.T) {
	e, a := managedFixture(t)
	entered, release := make(chan struct{}), make(chan struct{})
	b := &fakeManagedRefresher{reply: func(call int, _ string) (oauthbrokerclient.Tokens, error) {
		if call == 1 {
			close(entered)
			<-release
		}
		return renewed(e, "renewed-access", "held-refresh", time.Hour), nil
	}}
	e.svc.managedRefresher = b
	e.saveManaged(a, "held-refresh", e.svc.now().Add(tokenSkew/2))
	results := make(chan error, 2)
	go func() { _, err := e.managedToken(a); results <- err }()
	<-entered
	go func() { _, err := e.managedToken(a); results <- err }()
	time.Sleep(50 * time.Millisecond)
	close(release)
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if len(b.tokensSent()) != 1 {
		t.Fatalf("%d broker calls", len(b.tokensSent()))
	}
}

func TestManagedRefreshDoesNotOverwriteAReconnectMadeWhileTheBrokerWasCalled(t *testing.T) {
	e, a := managedFixture(t)
	e.svc.managedRefresher = &fakeManagedRefresher{reply: func(int, string) (oauthbrokerclient.Tokens, error) {
		e.saveManaged(a, "reconnected-refresh", e.svc.now().Add(time.Hour))
		return renewed(e, "stale-renewal", "held-refresh", time.Hour), nil
	}}
	e.saveManaged(a, "held-refresh", e.svc.now().Add(tokenSkew/2))
	tok, err := e.managedToken(a)
	if tok != nil || !errors.Is(err, errConnectionNotFound) {
		t.Fatalf("handed out a token after a reconnect: %v", err)
	}
	if held := e.heldBy(a); held.Refresh != "reconnected-refresh" || held.Access == "stale-renewal" {
		t.Fatal("the reconnected credential was overwritten")
	}
}

func TestManagedRefreshRechecksTheConnectionAfterTheBrokerAnswers(t *testing.T) {
	cases := map[string]func(e *env, a connectActor){
		"the connection was removed": func(e *env, a connectActor) {
			if _, err := e.db.Exec(`DELETE FROM integration_connections WHERE integration_id = ? AND user_id = ?`, a.integration, a.user); err != nil {
				e.t.Fatal(err)
			}
		},
		"the person left the workspace": func(e *env, a connectActor) {
			if _, err := e.db.Exec(`DELETE FROM memberships WHERE user_id = ? AND workspace_id = ?`, a.user, a.workspace); err != nil {
				e.t.Fatal(err)
			}
		},
		"the integration was disabled": func(e *env, a connectActor) {
			if _, err := e.db.Exec(`UPDATE integrations SET disabled_at = ? WHERE id = ?`, e.store.stamp(e.svc.now()), a.integration); err != nil {
				e.t.Fatal(err)
			}
		},
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			e, a := managedFixture(t)
			e.svc.managedRefresher = &fakeManagedRefresher{reply: func(int, string) (oauthbrokerclient.Tokens, error) {
				return renewed(e, "renewed-access", "held-refresh", time.Hour), nil
			}}
			e.saveManaged(a, "held-refresh", e.svc.now().Add(tokenSkew/2))
			e.svc.afterRefresh = func() { change(e, a) }
			tok, err := e.managedToken(a)
			if tok != nil || err == nil {
				t.Fatal("a token was handed out after the connection changed")
			}
		})
	}
}

func (e *env) rawConnection(a connectActor) (state string, sealed []byte) {
	e.t.Helper()
	err := e.db.QueryRow(`SELECT c.state, t.sealed FROM integration_connections c
		JOIN integration_connection_tokens t ON t.connection_id = c.id
		WHERE c.integration_id = ? AND c.user_id = ?`, a.integration, a.user).Scan(&state, &sealed)
	if err != nil {
		e.t.Fatal(err)
	}
	return state, sealed
}

func TestManagedRefreshWritesNothingAfterTheConnectionBecomesUnusable(t *testing.T) {
	changes := map[string]func(e *env, a connectActor){
		"the integration was disabled": func(e *env, a connectActor) {
			if _, err := e.db.Exec(`UPDATE integrations SET disabled_at = ? WHERE id = ?`, e.store.stamp(e.svc.now()), a.integration); err != nil {
				e.t.Fatal(err)
			}
		},
		"the person was disabled": func(e *env, a connectActor) {
			if _, err := e.db.Exec(`UPDATE users SET disabled_at = ? WHERE id = ?`, e.store.stamp(e.svc.now()), a.user); err != nil {
				e.t.Fatal(err)
			}
		},
	}
	answers := map[string]func(e *env) (oauthbrokerclient.Tokens, error){
		"the broker renewed": func(e *env) (oauthbrokerclient.Tokens, error) {
			return renewed(e, "renewed-access", "held-refresh", time.Hour), nil
		},
		"the broker refused the grant": func(*env) (oauthbrokerclient.Tokens, error) {
			return oauthbrokerclient.Tokens{}, oauthbrokerclient.ErrGrantRefused
		},
	}
	for changeName, change := range changes {
		for answerName, answer := range answers {
			t.Run(changeName+" and "+answerName, func(t *testing.T) {
				e, a := managedFixture(t)
				e.svc.managedRefresher = &fakeManagedRefresher{reply: func(int, string) (oauthbrokerclient.Tokens, error) { return answer(e) }}
				e.saveManaged(a, "held-refresh", e.svc.now().Add(tokenSkew/2))
				stateBefore, sealedBefore := e.rawConnection(a)
				e.svc.afterRefresh = func() { change(e, a) }
				if tok, err := e.managedToken(a); tok != nil || err == nil {
					t.Fatal("a token was handed out after the connection became unusable")
				}
				state, sealed := e.rawConnection(a)
				if state != stateBefore || !bytes.Equal(sealed, sealedBefore) {
					t.Fatalf("the connection was written after it became unusable: state %q", state)
				}
			})
		}
	}
}

func TestManagedRefreshNeverSendsAnotherMembersToken(t *testing.T) {
	e := newEnv(t, "https://work.example")
	owner, ws := e.setup()
	id, _ := setupDriveOAuth(t, e, owner, ws)
	a := connectActor{workspace: ws, integration: id, user: owner.id}
	other := e.invite(owner, ws, "member@example.com", "member")
	b := connectActor{workspace: a.workspace, integration: a.integration, user: other.id}
	fake := &fakeManagedRefresher{reply: func(_ int, token string) (oauthbrokerclient.Tokens, error) {
		return renewed(e, "access-for-"+token, token, time.Hour), nil
	}}
	e.svc.managedRefresher = fake
	e.saveManaged(a, "refresh-of-a", e.svc.now().Add(tokenSkew/2))
	e.saveManaged(b, "refresh-of-b", e.svc.now().Add(tokenSkew/2))

	tok, err := e.managedToken(b)
	if err != nil || tok.AccessToken != "access-for-refresh-of-b" {
		t.Fatalf("member: %v", err)
	}
	if got := fake.tokensSent(); len(got) != 1 || got[0] != "refresh-of-b" {
		t.Fatalf("broker was called %d times", len(got))
	}
	if held := e.heldBy(a); held.Access != "old-access-refresh-of-a" || held.Refresh != "refresh-of-a" {
		t.Fatal("the other member's connection changed")
	}
	c := connectActor{workspace: a.workspace, integration: a.integration, user: other.id + 100}
	if _, err := e.managedToken(c); !errors.Is(err, errConnectionNotFound) || len(fake.tokensSent()) != 1 {
		t.Fatal("a person with no connection reached the broker")
	}
}

func TestManagedRefreshWritesNoAuditEventAndLeaksNothingInTheError(t *testing.T) {
	e, a := managedFixture(t)
	secret := "refresh-" + "credential-value"
	e.svc.managedRefresher = &fakeManagedRefresher{reply: func(int, string) (oauthbrokerclient.Tokens, error) {
		return oauthbrokerclient.Tokens{}, errors.New("upstream rejected " + secret)
	}}
	e.saveManaged(a, secret, e.svc.now().Add(tokenSkew/2))
	audits := e.count(`SELECT count(*) FROM audit_events`)
	_, err := e.managedToken(a)
	if err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("no error: %v, carries the token: %v", err == nil, err != nil && strings.Contains(err.Error(), secret))
	}
	if e.count(`SELECT count(*) FROM audit_events`) != audits {
		t.Fatal("a refresh was audited")
	}
}
