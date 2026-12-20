package serversettings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/config"
)

var tokenSeq atomic.Int64

func (w *world) tokenAt(owner int64, created time.Time, expires *time.Time) {
	w.t.Helper()
	var until any
	if expires != nil {
		until = expires.UTC().Format(sessionStamp)
	}
	w.exec(`INSERT INTO access_tokens (user_id, workspace_id, name, token_hash, created_at, expires_at) VALUES (?, ?, 'laptop', ?, ?, ?)`,
		owner, w.setup, fmt.Sprintf("token-%d", tokenSeq.Add(1)), created.UTC().Format(sessionStamp), until)
}

func (w *world) tokens() int { return w.count(`SELECT count(*) FROM access_tokens`) }

func (w *world) tokenEvents() int {
	return w.count(`SELECT count(*) FROM audit_events WHERE action = 'server_setting_changed' AND details LIKE '%access_token_max_days%'`)
}

type tokenState struct{ rows, events, tokens int }

func (w *world) tokenSnapshot() tokenState { return tokenState{w.rows(), w.tokenEvents(), w.tokens()} }

func (w *world) wantTokensUnchanged(was tokenState) {
	w.t.Helper()
	if now := w.tokenSnapshot(); now != was {
		w.t.Fatalf("a refused change wrote: %+v, was %+v", now, was)
	}
}

func (w *world) agedTokens() {
	forever := func(age time.Duration) { w.tokenAt(w.member, savedAt.Add(-age), nil) }
	forever(200 * day)
	forever(120 * day)
	forever(95 * day)
	forever(10 * day)
	later := savedAt.Add(60 * day)
	w.tokenAt(w.admin, savedAt.Add(-100*day), &later)
	gone := savedAt.Add(-day)
	w.tokenAt(w.admin, savedAt.Add(-300*day), &gone)
}

func TestALoweredTokenCapIsRefusedUnlessTheReceiptIsOfThatPreview(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	ctx := context.Background()
	w.agedTokens()
	cap90 := []Change{Set("access_token_max_days", "90")}
	im := w.preview(s, cap90...)
	good := receiptOf(t, im, "access_token_max_days")
	if good.Count != 4 {
		t.Fatalf("the preview counted %d tokens, want the 4 live ones older than 90 days", good.Count)
	}
	if len(im.Removals) != 1 || im.Removals[0].Unit != UnitTokens || im.Removals[0].Count != 4 {
		t.Fatalf("removals: %+v", im.Removals)
	}
	other := receiptOf(t, w.preview(s, Set("access_token_max_days", "30")), "access_token_max_days")
	smaller := good
	smaller.Count--
	asOther := s.IssueReceipt(w.admin, "access_token_max_days", "off", "90", 4)
	sessions := receiptOf(t, w.preview(s, Set("session_lifetime", "120")), "session_lifetime")
	relabelled := sessions
	relabelled.Setting = "access_token_max_days"

	for _, receipts := range [][]Receipt{nil, {other}, {relabelled}, {asOther}, {smaller}} {
		was := w.tokenSnapshot()
		_, err := s.ApplyReceipts(ctx, w.op, cap90, receipts)
		wantReceiptRefusal(t, err, "access_token_max_days", 4)
		w.wantTokensUnchanged(was)
	}
	was := w.tokenSnapshot()
	wantReceiptRefusal(t, s.Update(ctx, w.op, cap90), "access_token_max_days", 4)
	w.wantTokensUnchanged(was)

	w.tokenAt(w.member, savedAt.Add(-150*day), nil)
	was = w.tokenSnapshot()
	_, err := s.ApplyReceipts(ctx, w.op, cap90, []Receipt{good})
	wantReceiptRefusal(t, err, "access_token_max_days", 5)
	w.wantTokensUnchanged(was)
}

func TestAConfirmedTokenCapEndsTheOlderTokensAndIsAudited(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	ctx := context.Background()
	w.agedTokens()
	cap90 := []Change{Set("access_token_max_days", "90")}
	good := receiptOf(t, w.preview(s, cap90...), "access_token_max_days")
	if _, err := s.ApplyReceipts(ctx, w.op, cap90, []Receipt{good}); err != nil {
		t.Fatal(err)
	}
	if w.tokens() != 2 {
		t.Fatalf("%d tokens are left, want the 1 younger than 90 days and the 1 that had already expired", w.tokens())
	}
	if w.tokenEvents() != 1 || w.events() != 1 {
		t.Fatalf("%d token events, %d generic ones", w.tokenEvents(), w.events())
	}
	var details string
	if err := w.db.QueryRow(`SELECT details FROM audit_events WHERE action = 'server_setting_changed'`).Scan(&details); err != nil {
		t.Fatal(err)
	}
	var d map[string]any
	_ = json.Unmarshal([]byte(details), &d)
	if d["setting"] != "access_token_max_days" || d["from"] != "off" || d["to"] != "90" {
		t.Fatalf("the event: %v", d)
	}

	if err := s.Update(ctx, w.op, []Change{Set("access_token_max_days", "365")}); err != nil {
		t.Fatalf("raising needs no receipt: %v", err)
	}
	if err := s.Update(ctx, w.op, []Change{Set("access_token_max_days", "off")}); err != nil {
		t.Fatalf("off needs no receipt: %v", err)
	}
	if w.tokens() != 2 || w.tokenEvents() != 3 {
		t.Fatalf("raising changed %d tokens, %d events", w.tokens(), w.tokenEvents())
	}
	wantReceiptRefusal(t, s.Update(ctx, w.op, []Change{Set("access_token_max_days", "365")}), "access_token_max_days", 0)
}

func TestATokenTheCapAlreadyRefusedIsDeletedWhenTheCapIsRaisedOrTurnedOff(t *testing.T) {
	for name, next := range map[string]string{"raised": "365", "off": "off"} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			s := w.production(host(t, nil, nil))
			ctx := context.Background()
			cap30 := []Change{Set("access_token_max_days", "30")}
			good := receiptOf(t, w.preview(s, cap30...), "access_token_max_days")
			if _, err := s.ApplyReceipts(ctx, w.op, cap30, []Receipt{good}); err != nil {
				t.Fatal(err)
			}
			w.tokenAt(w.member, savedAt.Add(-10*day), nil)
			w.tokenAt(w.member, savedAt.Add(-31*day), nil)
			if err := s.Update(ctx, w.op, []Change{Set("access_token_max_days", next)}); err != nil {
				t.Fatalf("needs no receipt: %v", err)
			}
			if got := w.tokens(); got != 1 {
				t.Fatalf("%d tokens are left, want only the one younger than the old cap", got)
			}
			if got := w.count(`SELECT count(*) FROM access_tokens WHERE created_at <= ?`, savedAt.Add(-30*day).UTC().Format(sessionStamp)); got != 0 {
				t.Fatalf("%d tokens the old cap had ended are back", got)
			}
		})
	}
}

func TestOnlyTheOperatorMayChangeTheTokenCap(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	ctx := context.Background()
	w.agedTokens()
	was := w.tokenSnapshot()
	for name, who := range map[string]int64{"an admin of another workspace": w.admin, "a member": w.member, "nobody": 0} {
		change := []Change{Set("access_token_max_days", "30")}
		if err := s.Update(ctx, who, change); !errors.Is(err, ErrNotOperator) {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := s.Impact(ctx, who, change); !errors.Is(err, ErrNotOperator) {
			t.Errorf("%s, previewing: %v", name, err)
		}
		if _, err := s.ApplyReceipts(ctx, who, change, []Receipt{s.IssueReceipt(who, "access_token_max_days", "off", "30", 4)}); !errors.Is(err, ErrNotOperator) {
			t.Errorf("%s, with a receipt: %v", name, err)
		}
	}
	w.wantTokensUnchanged(was)
}

func TestTokenCapValuesOutsideTheirRangeAreRefused(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	ctx := context.Background()
	for _, change := range []Change{
		Set("access_token_max_days", "0"), Set("access_token_max_days", "366"), Set("access_token_max_days", "-1"), Set("access_token_max_days", "1h"),
	} {
		wantReason(t, s.Update(ctx, w.op, []Change{change}), ReasonRejected)
	}
	if w.rows() != 0 {
		t.Fatal("an invalid value was written")
	}
}

func TestTheDefaultLeavesTokensAsTheyAre(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	if got := find(t, s, "access_token_max_days"); got.Value != "off" || got.Source != SourceDefault || !got.Editable {
		t.Fatalf("the cap: %+v", got)
	}
	w.agedTokens()
	im := w.preview(s, Set("access_token_max_days", "off"))
	if len(im.Receipts) != 0 || len(im.Removals) != 0 {
		t.Fatalf("the default was previewed with %+v", im)
	}
	if w.tokens() != 6 {
		t.Fatalf("%d tokens", w.tokens())
	}
}

func TestAHostThatPinsTheTokenCapKeepsItFromTheScreen(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, []string{"-access-token-max-days", "30"}, nil))
	if got := find(t, s, "access_token_max_days"); got.Value != "30" || got.Source != SourceHost {
		t.Fatalf("the cap: %+v", got)
	}
	was := w.tokenSnapshot()
	if err := s.Update(context.Background(), w.op, []Change{Set("access_token_max_days", "10")}); err == nil {
		t.Fatal("the screen changed a pinned cap")
	}
	w.wantTokensUnchanged(was)
}

type tokenSink struct{ got []time.Duration }

func (f *tokenSink) SetAccessTokenMaxAge(d time.Duration) { f.got = append(f.got, d) }

func TestBindLiveHandsTheTokenCapToTheAccounts(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	f := &tokenSink{}
	s.BindLive(Consumers{Tokens: f})
	ctx := context.Background()
	w.lowered(s, Set("access_token_max_days", "45"))
	if len(f.got) != 1 || f.got[0] != 45*day {
		t.Fatalf("got %v", f.got)
	}
	if err := s.Update(ctx, w.op, []Change{Set("access_token_max_days", "off")}); err != nil {
		t.Fatal(err)
	}
	if len(f.got) != 2 || f.got[1] != 0 {
		t.Fatalf("got %v", f.got)
	}
	var zero config.Config
	if zero.AccessTokenMaxAge() != 0 {
		t.Fatalf("the zero config's cap: %v", zero.AccessTokenMaxAge())
	}
}
