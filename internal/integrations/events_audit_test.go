package integrations

import (
	"fmt"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/audit/audittest"
)

func (p *pay) failedEvent() (eventRow, refRow) {
	p.t.Helper()
	_, ref := p.sentInvoice(100, "EUR", "op-a-0001")
	p.put(Event{Kind: EventPaymentSucceeded, RefToken: ref.token, ObjectID: "cs_test_" + token(), PaymentID: "pi_" + token()[:20], AmountMinor: 1, Currency: "EUR"})
	p.drain()
	failed := p.lastEvent(EventPaymentSucceeded)
	p.mustEvent(failed, EventFailed, apierr.CodeIntegrationAmountMismatch)
	return failed, ref
}

func (p *pay) retryPath(integration, event int64) string {
	return wsPath(p.ws, fmt.Sprintf("integrations/%d/events/%d/retry", integration, event))
}

func TestARetryOfAFailedEventIsAudited(t *testing.T) {
	p := newPay(t, publicURL)
	failed, ref := p.failedEvent()
	p.retry(failed.id, http.StatusOK)

	got := p.events(p.ws, audit.IntegrationEventRetried)
	if len(got) != 1 {
		t.Fatalf("%d retry events, want 1", len(got))
	}
	ev := got[0]
	if ev.ActorID == nil || *ev.ActorID != p.owner.id || ev.TargetType != audit.TargetIntegration || ev.TargetID == nil || *ev.TargetID != p.in.ID ||
		ev.TargetCreatedAt == nil || ev.Details["provider"] != "stripe" || ev.Details["event_id"] != float64(failed.id) || len(ev.Details) != 2 {
		t.Fatalf("event = %+v", ev)
	}
	audittest.NoSecrets(t, p.db, map[string]string{"reference token": ref.token, "webhook secret": stripeHook})
}

func TestARefusedRetryOfAnEventIsNotAudited(t *testing.T) {
	p := newPay(t, publicURL)
	failed, ref := p.failedEvent()
	member := p.invite(p.owner, p.ws, "member@example.test", "member")
	foreign, foreignWs := p.otherWorkspace(p.owner)
	other := p.create(p.owner, p.ws, stripeBody("other"))
	p.put(Event{Kind: EventPaymentExpired, RefToken: ref.token, ObjectID: ref.object, AmountMinor: ref.amount, Currency: "EUR"})
	waiting := p.lastEvent(EventPaymentExpired)
	if waiting.state == EventFailed {
		t.Fatalf("event %+v should not have failed", waiting)
	}

	for name, tc := range map[string]struct {
		c      *client
		path   string
		status int
	}{
		"a member":            {member, p.retryPath(p.in.ID, failed.id), http.StatusForbidden},
		"a foreign workspace": {foreign, wsPath(foreignWs, fmt.Sprintf("integrations/%d/events/%d/retry", p.in.ID, failed.id)), http.StatusNotFound},
		"another integration": {p.owner, p.retryPath(other.ID, failed.id), http.StatusNotFound},
		"an unknown event":    {p.owner, p.retryPath(p.in.ID, 999999), http.StatusNotFound},
		"an event not failed": {p.owner, p.retryPath(p.in.ID, waiting.id), http.StatusConflict},
	} {
		if rec := tc.c.do(http.MethodPost, tc.path, nil); rec.Code != tc.status {
			t.Errorf("%s: answered %d, want %d", name, rec.Code, tc.status)
		}
	}
	if n := p.count(`SELECT count(*) FROM audit_events WHERE action = ?`, audit.IntegrationEventRetried); n != 0 {
		t.Fatalf("%d audit events for refused retries", n)
	}
	if p.lastEvent(EventPaymentSucceeded).state != EventFailed {
		t.Fatal("a refused retry changed the event")
	}
}

func TestARetryWhoseAuditEventCannotBeWrittenResetsNothing(t *testing.T) {
	p := newPay(t, publicURL)
	failed, _ := p.failedEvent()
	if _, err := p.db.Exec(`CREATE TRIGGER refuse_retry_audit BEFORE INSERT ON audit_events
		WHEN NEW.action = 'integration_event_retried' BEGIN SELECT RAISE(ABORT, 'refused'); END`); err != nil {
		t.Fatal(err)
	}
	expect(t, p.owner.do(http.MethodPost, p.retryPath(p.in.ID, failed.id), nil), http.StatusInternalServerError)
	if got := p.lastEvent(EventPaymentSucceeded); got.state != EventFailed {
		t.Fatalf("event after a failed audit write = %+v, want it still failed", got)
	}
}
