package serversettings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/config"
)

const sessionStamp = "2006-01-02T15:04:05.000Z"

var sessionSeq atomic.Int64

func (w *world) sessionAt(owner int64, created, seen time.Time) {
	w.t.Helper()
	w.exec(`INSERT INTO sessions (token_hash, public_id, user_id, created_at, last_seen_at, expires_at) VALUES (?, ?, ?, ?, ?, ?)`,
		fmt.Sprintf("hash-%d", sessionSeq.Add(1)), fmt.Sprintf("public-%d", sessionSeq.Add(1)), owner, created.UTC().Format(sessionStamp),
		seen.UTC().Format(sessionStamp), savedAt.Add(30*day).UTC().Format(sessionStamp))
}

func (w *world) sessions() int { return w.count(`SELECT count(*) FROM sessions`) }

func (w *world) sessionEvents() int {
	return w.count(`SELECT count(*) FROM audit_events WHERE action = 'session_policy_changed'`)
}

type sessionState struct{ rows, events, sessions, sessionEvents int }

func (w *world) sessionSnapshot() sessionState {
	return sessionState{w.rows(), w.events(), w.sessions(), w.sessionEvents()}
}

func (w *world) wantSessionsUnchanged(was sessionState) {
	w.t.Helper()
	if now := w.sessionSnapshot(); now != was {
		w.t.Fatalf("a refused change wrote: %+v, was %+v", now, was)
	}
}

func (w *world) agedSessions() {
	w.sessionAt(w.member, savedAt.Add(-3*time.Hour), savedAt.Add(-2*time.Minute))
	w.sessionAt(w.member, savedAt.Add(-4*time.Hour), savedAt.Add(-1*time.Minute))
	w.sessionAt(w.admin, savedAt.Add(-5*time.Hour), savedAt.Add(-3*time.Minute))
	w.sessionAt(w.member, savedAt.Add(-10*time.Minute), savedAt.Add(-1*time.Minute))
	w.sessionAt(w.admin, savedAt.Add(-20*time.Minute), savedAt.Add(-2*time.Minute))
}

func TestALoweredSessionLifetimeIsRefusedUnlessTheReceiptIsOfThatPreview(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	ctx := context.Background()
	w.agedSessions()
	lower := []Change{Set("session_lifetime", "120")}
	im := w.preview(s, lower...)
	good := receiptOf(t, im, "session_lifetime")
	if good.Count != 3 {
		t.Fatalf("the preview counted %d sessions, want the 3 older than two hours", good.Count)
	}
	if len(im.Removals) != 1 || im.Removals[0].Unit != UnitSessions || im.Removals[0].Count != 3 {
		t.Fatalf("removals: %+v", im.Removals)
	}
	other := receiptOf(t, w.preview(s, Set("session_lifetime", "240")), "session_lifetime")
	smaller := good
	smaller.Count--
	idle := receiptOf(t, w.preview(s, Set("session_idle_timeout", "15")), "session_idle_timeout")
	relabelled := idle
	relabelled.Setting = "session_lifetime"
	asOther := s.IssueReceipt(w.admin, "session_lifetime", "43200", "120", 3)

	for _, receipts := range [][]Receipt{nil, {other}, {idle}, {relabelled}, {asOther}, {smaller}} {
		was := w.sessionSnapshot()
		_, err := s.ApplyReceipts(ctx, w.op, lower, receipts)
		wantReceiptRefusal(t, err, "session_lifetime", 3)
		w.wantSessionsUnchanged(was)
	}

	was := w.sessionSnapshot()
	wantReceiptRefusal(t, s.Update(ctx, w.op, lower), "session_lifetime", 3)
	w.wantSessionsUnchanged(was)

	w.sessionAt(w.member, savedAt.Add(-6*time.Hour), savedAt)
	was = w.sessionSnapshot()
	_, err := s.ApplyReceipts(ctx, w.op, lower, []Receipt{good})
	wantReceiptRefusal(t, err, "session_lifetime", 4)
	w.wantSessionsUnchanged(was)
}

func TestAConfirmedSessionLifetimeEndsTheOlderSessionsAndIsAudited(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	ctx := context.Background()
	w.agedSessions()
	lower := []Change{Set("session_lifetime", "120")}
	good := receiptOf(t, w.preview(s, lower...), "session_lifetime")
	if _, err := s.ApplyReceipts(ctx, w.op, lower, []Receipt{good}); err != nil {
		t.Fatal(err)
	}
	if w.sessions() != 2 {
		t.Fatalf("%d sessions are left, want the 2 younger than two hours", w.sessions())
	}
	if w.sessionEvents() != 1 || w.events() != 0 {
		t.Fatalf("%d session policy events and %d generic ones", w.sessionEvents(), w.events())
	}
	var details string
	if err := w.db.QueryRow(`SELECT details FROM audit_events WHERE action = 'session_policy_changed'`).Scan(&details); err != nil {
		t.Fatal(err)
	}
	var d map[string]any
	_ = json.Unmarshal([]byte(details), &d)
	if d["setting"] != "session_lifetime" || d["from"] != "43200" || d["to"] != "120" || len(d) != 3 {
		t.Fatalf("the event: %v", d)
	}

	if err := s.Update(ctx, w.op, []Change{Set("session_lifetime", "43200")}); err != nil {
		t.Fatalf("raising back needs no receipt: %v", err)
	}
	if w.sessions() != 2 || w.sessionEvents() != 2 {
		t.Fatalf("raising changed %d sessions, %d events", w.sessions(), w.sessionEvents())
	}
}

func TestALoweredIdleTimeoutIsRefusedUnlessTheReceiptIsOfThatPreviewAndEndsTheIdleSessions(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	ctx := context.Background()
	w.sessionAt(w.member, savedAt.Add(-48*time.Hour), savedAt.Add(-3*time.Hour))
	w.sessionAt(w.member, savedAt.Add(-48*time.Hour), savedAt.Add(-90*time.Minute))
	w.sessionAt(w.admin, savedAt.Add(-48*time.Hour), savedAt.Add(-31*time.Minute))
	w.sessionAt(w.admin, savedAt.Add(-48*time.Hour), savedAt.Add(-5*time.Minute))
	lower := []Change{Set("session_idle_timeout", "30")}
	was := w.sessionSnapshot()
	wantReceiptRefusal(t, s.Update(ctx, w.op, lower), "session_idle_timeout", 3)
	w.wantSessionsUnchanged(was)
	good := receiptOf(t, w.preview(s, lower...), "session_idle_timeout")
	if good.Count != 3 {
		t.Fatalf("counted %d idle sessions, want 3", good.Count)
	}
	if _, err := s.ApplyReceipts(ctx, w.op, lower, []Receipt{good}); err != nil {
		t.Fatal(err)
	}
	if w.sessions() != 1 || w.sessionEvents() != 1 {
		t.Fatalf("%d sessions and %d events after the change", w.sessions(), w.sessionEvents())
	}
	if err := s.Update(ctx, w.op, []Change{Set("session_idle_timeout", "1440")}); err != nil {
		t.Fatalf("a longer idle timeout needs no receipt: %v", err)
	}
	if err := s.Update(ctx, w.op, []Change{Set("session_idle_timeout", "off")}); err != nil {
		t.Fatalf("off needs no receipt: %v", err)
	}
	wantReceiptRefusal(t, s.Update(ctx, w.op, []Change{Set("session_idle_timeout", "1440")}), "session_idle_timeout", 0)
}

func TestOffToAnIdleTimeoutIsAShorteningThatNeedsAReceipt(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	ctx := context.Background()
	w.sessionAt(w.member, savedAt.Add(-48*time.Hour), savedAt.Add(-3*time.Hour))
	wantReceiptRefusal(t, s.Update(ctx, w.op, []Change{Set("session_idle_timeout", "15")}), "session_idle_timeout", 1)
}

func TestOnlyTheOperatorMayChangeTheSessionPolicy(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	ctx := context.Background()
	w.agedSessions()
	was := w.sessionSnapshot()
	for name, who := range map[string]int64{"an admin of another workspace": w.admin, "a member": w.member, "nobody": 0} {
		for _, change := range [][]Change{{Set("session_lifetime", "120")}, {Set("session_idle_timeout", "15")}} {
			if err := s.Update(ctx, who, change); !errors.Is(err, ErrNotOperator) {
				t.Errorf("%s: %v", name, err)
			}
			if _, err := s.Impact(ctx, who, change); !errors.Is(err, ErrNotOperator) {
				t.Errorf("%s, previewing: %v", name, err)
			}
		}
	}
	w.wantSessionsUnchanged(was)
}

func TestSessionPolicyValuesOutsideTheirRangesAreRefused(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	ctx := context.Background()
	for _, change := range []Change{
		Set("session_lifetime", "59"), Set("session_lifetime", "43201"), Set("session_lifetime", "off"), Set("session_lifetime", "1h"),
		Set("session_idle_timeout", "14"), Set("session_idle_timeout", "43201"), Set("session_idle_timeout", "0"),
	} {
		wantReason(t, s.Update(ctx, w.op, []Change{change}), ReasonRejected)
	}
	if w.rows() != 0 {
		t.Fatal("an invalid value was written")
	}
}

func TestTheDefaultsLeaveSessionsAsTheyAre(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	if got := find(t, s, "session_lifetime"); got.Value != "43200" || got.Source != SourceDefault {
		t.Fatalf("lifetime: %+v", got)
	}
	if got := find(t, s, "session_idle_timeout"); got.Value != "off" || got.Source != SourceDefault {
		t.Fatalf("idle: %+v", got)
	}
	w.agedSessions()
	im := w.preview(s, Set("session_lifetime", "43200"), Set("session_idle_timeout", "off"))
	if len(im.Receipts) != 0 || len(im.Removals) != 0 {
		t.Fatalf("the defaults were previewed with %+v", im)
	}
}

type sessionSink struct{ got []auth.SessionPolicy }

func (f *sessionSink) SetSessionPolicy(p auth.SessionPolicy) { f.got = append(f.got, p) }

func TestBindLiveHandsTheSessionPolicyToTheAccounts(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	f := &sessionSink{}
	s.BindLive(Consumers{Sessions: f})
	ctx := context.Background()
	w.lowered(s, Set("session_idle_timeout", "45"))
	wantFirst := auth.SessionPolicy{Lifetime: config.MaxSessionMinutes * time.Minute, Idle: 45 * time.Minute}
	if len(f.got) != 1 || f.got[0] != wantFirst {
		t.Fatalf("got %+v, want %+v", f.got, wantFirst)
	}
	w.agedSessions()
	if err := s.Update(ctx, w.op, []Change{Set("session_idle_timeout", "off")}); err != nil {
		t.Fatal(err)
	}
	if len(f.got) != 2 || f.got[1].Idle != 0 {
		t.Fatalf("got %+v", f.got)
	}
}
