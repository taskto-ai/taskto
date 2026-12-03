package integrations

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/oauthbrokerclient"
)

type fakeManagedBroker struct {
	calls  atomic.Int32
	result func() (oauthbrokerclient.Tokens, error)
}

func (b *fakeManagedBroker) Origin() string { return testBrokerOrigin }

func (b *fakeManagedBroker) Start(context.Context) (oauthbrokerclient.Start, error) {
	return oauthbrokerclient.Start{AuthorizationURL: "https://accounts.google.com/consent", Poll: "private-poll"}, nil
}
func (b *fakeManagedBroker) Result(_ context.Context, poll string) (oauthbrokerclient.Tokens, error) {
	if poll != "private-poll" {
		panic("wrong poll credential")
	}
	b.calls.Add(1)
	return b.result()
}
func managedFixture(t *testing.T) (*env, connectActor) {
	t.Helper()
	e := newEnv(t, "https://work.example")
	owner, ws := e.setup()
	id := setupManagedDrive(t, e, owner, ws)
	var session int64
	if err := e.db.QueryRow(`SELECT id FROM sessions WHERE user_id = ?`, owner.id).Scan(&session); err != nil {
		t.Fatal(err)
	}
	return e, connectActor{workspace: ws, integration: id, user: owner.id, session: session}
}
func TestManagedHandoffBindingAndRetry(t *testing.T) {
	e, a := managedFixture(t)
	ctx := context.Background()
	b := &fakeManagedBroker{result: func() (oauthbrokerclient.Tokens, error) {
		return oauthbrokerclient.Tokens{}, oauthbrokerclient.ErrPending
	}}
	var p managedHandoffs
	id, url, err := p.start(ctx, e.svc, b, a)
	if err != nil || id == "private-poll" || url == "" {
		t.Fatalf("start: %v", err)
	}
	for _, other := range []connectActor{{workspace: a.workspace + 1, integration: a.integration, user: a.user, session: a.session}, {workspace: a.workspace, integration: a.integration + 1, user: a.user, session: a.session}, {workspace: a.workspace, integration: a.integration, user: a.user + 1, session: a.session}, {workspace: a.workspace, integration: a.integration, user: a.user, session: a.session + 1}} {
		if err := p.complete(ctx, e.svc, b, id, other); !errors.Is(err, errOAuthState) {
			t.Fatalf("wrong actor: %v", err)
		}
	}
	if b.calls.Load() != 0 {
		t.Fatal("wrong actor contacted broker")
	}
	if err := p.complete(ctx, e.svc, b, id, a); !errors.Is(err, oauthbrokerclient.ErrPending) {
		t.Fatal(err)
	}
	b.result = func() (oauthbrokerclient.Tokens, error) {
		return oauthbrokerclient.Tokens{AccessToken: "access", RefreshToken: "refresh", ExpiresAt: e.svc.now().Add(time.Hour)}, nil
	}
	if err := p.complete(ctx, e.svc, b, id, a); err != nil {
		t.Fatalf("result: %v", err)
	}
	if err := p.complete(ctx, e.svc, b, id, a); !errors.Is(err, errOAuthState) {
		t.Fatal("result replayed")
	}
}
func TestManagedHandoffRevocationAndConcurrentPoll(t *testing.T) {
	e, a := managedFixture(t)
	ctx := context.Background()
	entered, release := make(chan struct{}), make(chan struct{})
	b := &fakeManagedBroker{result: func() (oauthbrokerclient.Tokens, error) {
		close(entered)
		<-release
		return oauthbrokerclient.Tokens{AccessToken: "access", RefreshToken: "refresh", ExpiresAt: e.svc.now().Add(time.Hour)}, nil
	}}
	var p managedHandoffs
	id, _, err := p.start(ctx, e.svc, b, a)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { err := p.complete(ctx, e.svc, b, id, a); done <- err }()
	<-entered
	if err := p.complete(ctx, e.svc, b, id, a); !errors.Is(err, errOAuthState) {
		t.Fatal("concurrent poll accepted")
	}
	if _, err := e.db.Exec(`DELETE FROM sessions WHERE id = ?`, a.session); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-done; err == nil {
		t.Fatal("completed handoff after session revocation")
	}
	if _, err := e.store.connectionOf(ctx, e.db, a.workspace, a.integration, a.user); !errors.Is(err, errConnectionNotFound) {
		t.Fatal("credential persisted after revocation")
	}
	if b.calls.Load() != 1 {
		t.Fatal("concurrent broker calls")
	}
	if err := p.complete(ctx, e.svc, b, id, a); !errors.Is(err, errOAuthState) {
		t.Fatal("revoked result retained")
	}
}

func TestManagedHandoffChecksAccessBeforePolling(t *testing.T) {
	e, a := managedFixture(t)
	ctx := context.Background()
	b := &fakeManagedBroker{result: func() (oauthbrokerclient.Tokens, error) {
		return oauthbrokerclient.Tokens{}, oauthbrokerclient.ErrPending
	}}
	var p managedHandoffs
	id, _, err := p.start(ctx, e.svc, b, a)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`DELETE FROM integration_spaces WHERE integration_id = ?`, a.integration); err != nil {
		t.Fatal(err)
	}
	if err := p.complete(ctx, e.svc, b, id, a); err == nil {
		t.Fatal("lost access accepted")
	}
	if b.calls.Load() != 0 {
		t.Fatal("contacted broker after access was removed")
	}
}

func TestManagedHandoffAmbiguousFailureIsTerminal(t *testing.T) {
	e, a := managedFixture(t)
	ctx := context.Background()
	b := &fakeManagedBroker{result: func() (oauthbrokerclient.Tokens, error) {
		return oauthbrokerclient.Tokens{}, oauthbrokerclient.ErrUnavailable
	}}
	var p managedHandoffs
	id, _, err := p.start(ctx, e.svc, b, a)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.complete(ctx, e.svc, b, id, a); !errors.Is(err, oauthbrokerclient.ErrUnavailable) {
		t.Fatal(err)
	}
	if err := p.complete(ctx, e.svc, b, id, a); !errors.Is(err, errOAuthState) {
		t.Fatal("ambiguous result retried")
	}
	if b.calls.Load() != 1 {
		t.Fatal("broker called again")
	}
}

func TestManagedHandoffSealsAndDoesNotRefreshAsCustom(t *testing.T) {
	e, a := managedFixture(t)
	ctx := context.Background()
	expiresAt := e.svc.now().Add(tokenSkew / 2).Truncate(time.Millisecond)
	b := &fakeManagedBroker{result: func() (oauthbrokerclient.Tokens, error) {
		return oauthbrokerclient.Tokens{AccessToken: "managed-access", RefreshToken: "managed-refresh", TokenType: "Bearer", ExpiresAt: expiresAt}, nil
	}}
	var p managedHandoffs
	id, _, err := p.start(ctx, e.svc, b, a)
	if err != nil {
		t.Fatal(err)
	}
	if err = p.complete(ctx, e.svc, b, id, a); err != nil {
		t.Fatal(err)
	}
	c, err := e.store.connectionOf(ctx, e.db, a.workspace, a.integration, a.user)
	if err != nil {
		t.Fatal(err)
	}
	if c.expires != e.store.stamp(expiresAt) {
		t.Fatalf("stored expiry = %q, want %v", c.expires, expiresAt)
	}
	if bytes.Contains(c.sealed, []byte("managed-access")) || bytes.Contains(c.sealed, []byte("managed-refresh")) {
		t.Fatal("plaintext credential")
	}
	held, err := e.store.openTokens(c, a.user)
	if err != nil || !held.Managed || held.Refresh != "managed-refresh" {
		t.Fatalf("sealed credential: %v", err)
	}
	if _, err := e.store.openTokens(c, a.user+1); err == nil {
		t.Fatal("another member opened credential")
	}
	if _, err := e.store.connectionOf(ctx, e.db, a.workspace, a.integration, a.user+1); err == nil {
		t.Fatal("another member found connection")
	}
	src, err := e.svc.TokenFor(ctx, a.workspace, a.integration, a.user)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := src.Token(); !errors.Is(err, errConnectionExpired) {
		t.Fatalf("managed refresh: %v", err)
	}
}

func TestManagedHandoffRejectsExpiredResult(t *testing.T) {
	e, a := managedFixture(t)
	ctx := t.Context()
	b := &fakeManagedBroker{result: func() (oauthbrokerclient.Tokens, error) {
		return oauthbrokerclient.Tokens{AccessToken: "access", RefreshToken: "refresh", ExpiresAt: e.svc.now().Add(-time.Second)}, nil
	}}
	var p managedHandoffs
	id, _, err := p.start(ctx, e.svc, b, a)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.complete(ctx, e.svc, b, id, a); !errors.Is(err, oauthbrokerclient.ErrUnavailable) {
		t.Fatalf("expired result: %v", err)
	}
	if _, err := e.store.connectionOf(ctx, e.db, a.workspace, a.integration, a.user); !errors.Is(err, errConnectionNotFound) {
		t.Fatal("expired result was stored")
	}
}

func setupManagedDrive(t *testing.T, e *env, owner *client, ws int64) int64 {
	t.Helper()
	body := oauthBody("drive")
	body["provider"] = "google_drive"
	body["settings"] = map[string]string{SettingClientID: googleTestClientID}
	in := e.create(owner, ws, body)
	expect(t, owner.do(http.MethodPut, wsPath(ws, fmt.Sprintf("integrations/%d/spaces", in.ID)), map[string]any{"spaces": []int64{e.privateSpace(owner, ws)}}), http.StatusOK)
	return in.ID
}

func TestAFullHandoffTableRefusesAStartAndKeepsTheCallersLastHandoff(t *testing.T) {
	e, a := managedFixture(t)
	ctx := context.Background()
	b := &fakeManagedBroker{result: func() (oauthbrokerclient.Tokens, error) {
		return oauthbrokerclient.Tokens{AccessToken: "access", RefreshToken: "refresh", ExpiresAt: e.svc.now().Add(time.Hour)}, nil
	}}
	var p managedHandoffs
	first, _, err := p.start(ctx, e.svc, b, a)
	if err != nil {
		t.Fatal(err)
	}
	p.mu.Lock()
	for i := 0; len(p.entries) < 1024; i++ {
		p.entries[fmt.Sprintf("other-%d", i)] = managedEntry{actor: connectActor{workspace: a.workspace, integration: a.integration, user: a.user + 1000 + int64(i)}, expires: e.svc.now().Add(time.Hour)}
	}
	p.mu.Unlock()
	if _, _, err := p.start(ctx, e.svc, b, a); err != nil {
		t.Fatalf("a replacement of the caller's own handoff was refused at the limit: %v", err)
	}
	if err := p.complete(ctx, e.svc, b, first, a); !errors.Is(err, errOAuthState) {
		t.Fatalf("the replaced handoff finished: %v", err)
	}
	p.mu.Lock()
	for k, v := range p.entries {
		if v.actor.sameConnection(a) {
			delete(p.entries, k)
		}
	}
	for i := 0; len(p.entries) < 1024; i++ {
		p.entries[fmt.Sprintf("fill-%d", i)] = managedEntry{actor: connectActor{workspace: a.workspace, integration: a.integration, user: a.user + 5000 + int64(i)}, expires: e.svc.now().Add(time.Hour)}
	}
	p.mu.Unlock()
	if _, _, err := p.start(ctx, e.svc, b, a); !errors.Is(err, errOAuthState) {
		t.Fatalf("a start into a full table: %v", err)
	}
	free := 0
	for {
		_, ok, _ := e.svc.managedStarts.Reserve(strconv.FormatInt(a.user, 10))
		if !ok {
			break
		}
		free++
	}
	if free != 4 {
		t.Fatalf("slots left after two admitted starts and a refused one = %d, want 4", free)
	}
}
