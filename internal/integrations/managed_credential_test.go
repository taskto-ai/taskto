package integrations

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"taskto.ai/taskto/internal/oauthbrokerclient"
)

type anotherBroker struct{ fakeManagedRefresher }

func (*anotherBroker) Origin() string { return "https://another-broker.example.test" }

func TestAHandoffSurvivesACredentialErrorAndFinishesOnceItIsFixed(t *testing.T) {
	e, a := managedFixture(t)
	ctx := context.Background()
	problems := []error{oauthbrokerclient.ErrNoCredential, oauthbrokerclient.ErrCredentialRefused}
	b := &fakeManagedBroker{}
	b.result = func() (oauthbrokerclient.Tokens, error) {
		if n := int(b.calls.Load()); n <= len(problems) {
			return oauthbrokerclient.Tokens{}, problems[n-1]
		}
		return oauthbrokerclient.Tokens{AccessToken: "access", RefreshToken: "refresh", ExpiresAt: e.svc.now().Add(time.Hour)}, nil
	}
	var p managedHandoffs
	id, _, err := p.start(ctx, e.svc, b, a)
	if err != nil {
		t.Fatal(err)
	}
	for range problems {
		err := p.complete(ctx, e.svc, b, id, a)
		if !credentialProblem(err) {
			t.Fatalf("a credential problem was reported as %v", err)
		}
		rec := httptest.NewRecorder()
		managedFail(rec, httptest.NewRequest(http.MethodPost, "/", nil), err)
		if rec.Code != http.StatusConflict || decodeCode(rec) != "integration_managed_credential" {
			t.Fatalf("status %d code %q", rec.Code, decodeCode(rec))
		}
	}
	if err := p.complete(ctx, e.svc, b, id, a); err != nil {
		t.Fatalf("the same handoff after the credential was fixed: %v", err)
	}
	if _, err := e.store.connectionOf(ctx, e.db, a.workspace, a.integration, a.user); err != nil {
		t.Fatalf("the connection was not saved: %v", err)
	}
}

func TestAStartWithoutACredentialMakesNoHandoffAndMapsToTheFixedCode(t *testing.T) {
	e, a := managedFixture(t)
	ctx := context.Background()
	var p managedHandoffs
	starter := startFailing{oauthbrokerclient.ErrNoCredential}
	if _, _, err := p.start(ctx, e.svc, starter, a); !credentialProblem(err) {
		t.Fatalf("start: %v", err)
	}
	if len(p.entries) != 0 {
		t.Fatal("a failed start left a handoff")
	}
	b := &fakeManagedBroker{}
	if _, _, err := p.start(ctx, e.svc, b, a); err != nil {
		t.Fatalf("a start after the credential was fixed: %v", err)
	}
}

type startFailing struct{ err error }

func (startFailing) Origin() string { return testBrokerOrigin }
func (s startFailing) Start(context.Context) (oauthbrokerclient.Start, error) {
	return oauthbrokerclient.Start{}, s.err
}
func (startFailing) Result(context.Context, string) (oauthbrokerclient.Tokens, error) {
	return oauthbrokerclient.Tokens{}, oauthbrokerclient.ErrUnavailable
}

func TestAManagedRenewalWithoutAnAcceptedCredentialLeavesTheConnectionAndRenewsAfterTheFix(t *testing.T) {
	for name, problem := range map[string]error{"not set": oauthbrokerclient.ErrNoCredential, "refused": oauthbrokerclient.ErrCredentialRefused} {
		t.Run(name, func(t *testing.T) {
			e, a := managedFixture(t)
			fixed := false
			b := &fakeManagedRefresher{reply: func(int, string) (oauthbrokerclient.Tokens, error) {
				if !fixed {
					return oauthbrokerclient.Tokens{}, problem
				}
				return renewed(e, "renewed-access", "held-refresh", time.Hour), nil
			}}
			e.svc.managedRefresher = b
			e.saveManaged(a, "held-refresh", e.svc.now().Add(tokenSkew/2))
			before := e.heldBy(a)
			if _, err := e.managedToken(a); !errors.Is(err, errConnectionUnreachable) {
				t.Fatalf("renewal: %v", err)
			}
			if e.connectionState(a) != connectionActive || e.heldBy(a) != before {
				t.Fatal("the connection or its sealed tokens changed")
			}
			fixed = true
			if tok, err := e.managedToken(a); err != nil || tok.AccessToken != "renewed-access" {
				t.Fatalf("after the fix: %v", err)
			}
		})
	}
}

func TestAConnectionOfOneBrokerIsNeverRenewedThroughAnother(t *testing.T) {
	e, a := managedFixture(t)
	other := &anotherBroker{fakeManagedRefresher{reply: func(int, string) (oauthbrokerclient.Tokens, error) {
		return renewed(e, "from-the-other-broker", "held-refresh", time.Hour), nil
	}}}
	e.svc.managedRefresher = other
	e.saveManaged(a, "held-refresh", e.svc.now().Add(tokenSkew/2))
	before := e.heldBy(a)
	if _, err := e.managedToken(a); err == nil {
		t.Fatal("a token was renewed through another broker")
	}
	if len(other.tokensSent()) != 0 {
		t.Fatal("the refresh token of a connection made through one broker reached another")
	}
	if e.heldBy(a) != before {
		t.Fatal("the connection changed")
	}
}

func decodeCode(rec *httptest.ResponseRecorder) string {
	var body struct {
		Code string `json:"code"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return body.Code
}

func TestTheStartAndFinishRoutesAnswerAMissingOrRefusedCredentialWithTheFixedCode(t *testing.T) {
	m := newManagedHTTP(t, nil)
	for name, problem := range map[string]error{
		"no credential here": oauthbrokerclient.ErrNoCredential,
		"credential refused": oauthbrokerclient.ErrCredentialRefused,
		"wrapped refusal":    errors.Join(errors.New("context"), oauthbrokerclient.ErrCredentialRefused),
		"wrapped missing":    errors.Join(errors.New("context"), oauthbrokerclient.ErrNoCredential),
	} {
		m.b.startErr = problem
		rec := m.member.do(http.MethodPost, m.route, nil)
		expectCode(t, rec, http.StatusConflict, "integration_managed_credential")
		if m.b.starts != 0 {
			t.Fatalf("%s: a failed start was counted as made", name)
		}
	}
	m.b.startErr = nil
	started := m.start(t, m.member)
	for _, problem := range []error{oauthbrokerclient.ErrNoCredential, oauthbrokerclient.ErrCredentialRefused} {
		m.b.result = func(string) (oauthbrokerclient.Tokens, error) { return oauthbrokerclient.Tokens{}, problem }
		expectCode(t, m.member.do(http.MethodPost, m.route+"/"+started.Handoff+"/finish", nil), http.StatusConflict, "integration_managed_credential")
		if m.connectionOf(m.member) {
			t.Fatal("a refused finish saved a connection")
		}
	}
	m.b.result = func(string) (oauthbrokerclient.Tokens, error) {
		return oauthbrokerclient.Tokens{AccessToken: managedAccess, RefreshToken: managedRefresh, TokenType: "Bearer", ExpiresAt: time.Now().Add(time.Hour)}, nil
	}
	expect(t, m.member.do(http.MethodPost, m.route+"/"+started.Handoff+"/finish", nil), http.StatusOK)
	if !m.connectionOf(m.member) {
		t.Fatal("the handoff did not finish once the credential was fixed")
	}
}
