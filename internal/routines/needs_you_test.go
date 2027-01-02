package routines

import (
	"testing"
	"time"

	"taskto.ai/taskto/internal/waiting"
)

func TestARoutineWaitsForItsOwnerUntilItIsAccepted(t *testing.T) {
	w := newRunWorld(t)
	w.coding(true, claudeAccount())
	titles := func(user int64) []string {
		t.Helper()
		got, err := w.svc.WaitingSource().Read(t.Context(), w.ws, user)
		if err != nil {
			t.Fatal(err)
		}
		out := []string{}
		for _, item := range got.Items {
			if item.Kind != waiting.KindRoutineAcceptance || item.Since == nil || item.Until != nil {
				t.Errorf("item %+v", item)
			}
			out = append(out, item.Title)
		}
		return out
	}
	w.create(w.bob, "On the built-in agent")
	if got := titles(w.bob); len(got) != 0 {
		t.Fatalf("a routine with nothing to accept is listed: %v", got)
	}
	r, err := w.propose("claude", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := titles(w.bob); len(got) != 1 || got[0] != "Proposed" {
		t.Fatalf("proposed: %v", got)
	}
	if got := titles(w.ann); len(got) != 0 {
		t.Fatalf("another member was told %v", got)
	}
	for name, step := range map[string][2]string{
		"an admin turned it off":   {`UPDATE routines SET paused_reason = 'admin' WHERE id = ?`, `UPDATE routines SET paused_reason = '' WHERE id = ?`},
		"its schedule is over":     {`UPDATE routines SET end_date = '2026-11-30' WHERE id = ?`, `UPDATE routines SET end_date = '' WHERE id = ?`},
		"its account was disabled": {`UPDATE users SET disabled_at = '2026-01-01' WHERE id = (SELECT owner_id FROM routines WHERE id = ?)`, `UPDATE users SET disabled_at = NULL WHERE id = (SELECT owner_id FROM routines WHERE id = ?)`},
	} {
		w.exec(step[0], r.ID)
		if got := titles(w.bob); len(got) != 0 {
			t.Errorf("%s: %v", name, got)
		}
		w.exec(step[1], r.ID)
	}
	if got := titles(w.bob); len(got) != 1 {
		t.Fatalf("back: %v", got)
	}
	w.exec(`UPDATE routines SET cli_account = 'claude.1', accepted_at = NULL WHERE id = ?`, r.ID)
	if got := titles(w.bob); len(got) != 1 {
		t.Fatalf("with an account chosen: %v", got)
	}
	w.exec(`UPDATE routines SET accepted_at = updated_at, accepted_by = owner_id, accepted_login = 7 WHERE id = ?`, r.ID)
	if got := titles(w.bob); len(got) != 0 {
		t.Fatalf("accepted: %v", got)
	}
}

func TestARoutineWaitsSinceItsAcceptanceWasNeeded(t *testing.T) {
	w := newRunWorld(t)
	w.coding(true, claudeAccount())
	r, err := w.propose("claude", "")
	if err != nil {
		t.Fatal(err)
	}
	since := func() *time.Time {
		t.Helper()
		got, err := w.svc.WaitingSource().Read(t.Context(), w.ws, w.bob)
		if err != nil || len(got.Items) != 1 {
			t.Fatalf("got %+v, %v", got, err)
		}
		return got.Items[0].Since
	}
	now := func() bool { at := since(); return at != nil && time.Since(*at).Abs() < time.Minute }
	if !now() {
		t.Fatalf("made: %v", since())
	}
	w.exec(`UPDATE routines SET unaccepted_since = 1000 WHERE id = ?`, r.ID)
	w.exec(`UPDATE routines SET notify = 'on_error', updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now') WHERE id = ?`, r.ID)
	if at := since(); at == nil || at.UnixMilli() != 1000 {
		t.Fatalf("another change moved it to %v", at)
	}
	w.exec(`UPDATE routines SET cli_account = 'claude.1' WHERE id = ?`, r.ID)
	if !now() {
		t.Fatalf("an account chosen: %v", since())
	}
	w.exec(`UPDATE routines SET accepted_at = updated_at, accepted_by = owner_id, accepted_login = 7, unaccepted_since = 1000 WHERE id = ?`, r.ID)
	w.exec(`UPDATE routines SET accepted_at = NULL, accepted_by = NULL, accepted_login = NULL WHERE id = ?`, r.ID)
	if !now() {
		t.Fatalf("its acceptance ended: %v", since())
	}
	w.exec(`UPDATE routines SET unaccepted_since = NULL WHERE id = ?`, r.ID)
	if since() != nil {
		t.Fatalf("one from before the upgrade: %v", since())
	}
}

func TestARunThatCanBeContinuedWaitsForItsOwnerUntilTheOfferEnds(t *testing.T) {
	w := newExpiredWorld(t)
	read := func(user int64) []waiting.Item {
		t.Helper()
		got, err := w.svc.ContinueSource().Read(t.Context(), w.ws, user)
		if err != nil {
			t.Fatal(err)
		}
		return got.Items
	}
	got := read(w.bob)
	if len(got) != 1 || got[0].Title != w.r.Title || got[0].Target != waiting.Routine(w.r.ID) || got[0].Since == nil || got[0].Until == nil {
		t.Fatalf("expired: %+v", got)
	}
	if offer := w.shown(w.r).ContinueUntil; offer == nil || *offer != got[0].Until.UTC().Format(timeFormat) {
		t.Fatalf("until %v, the routine's page says %v", got[0].Until, offer)
	}
	if got := read(w.ann); len(got) != 0 {
		t.Fatalf("another member was told %+v", got)
	}
	for name, step := range map[string][2]string{
		"an admin turned it off":     {`UPDATE routines SET paused_reason = 'admin' WHERE id = ?`, `UPDATE routines SET paused_reason = '' WHERE id = ?`},
		"its chat went on":           {`UPDATE conversations SET routine_interrupted = 1 WHERE origin_routine_id = ?`, `UPDATE conversations SET routine_interrupted = 0 WHERE origin_routine_id = ?`},
		"its chat is in the trash":   {`UPDATE conversations SET trashed_at = 1 WHERE origin_routine_id = ?`, `UPDATE conversations SET trashed_at = NULL WHERE origin_routine_id = ?`},
		"its account was disabled":   {`UPDATE users SET disabled_at = '2026-01-01' WHERE id = (SELECT owner_id FROM routines WHERE id = ?)`, `UPDATE users SET disabled_at = NULL WHERE id = (SELECT owner_id FROM routines WHERE id = ?)`},
		"its failure is another one": {`UPDATE routine_runs SET error_code = 'routine_failed' WHERE routine_id = ?`, `UPDATE routine_runs SET error_code = 'routine_approval_expired' WHERE routine_id = ?`},
	} {
		w.exec(step[0], w.r.ID)
		if got := read(w.bob); len(got) != 0 {
			t.Errorf("%s: %+v", name, got)
		}
		w.exec(step[1], w.r.ID)
	}
	if got := read(w.bob); len(got) != 1 {
		t.Fatalf("back: %+v", got)
	}
	before := w.now
	w.now = *read(w.bob)[0].Until
	if got := read(w.bob); len(got) != 0 {
		t.Fatalf("the offer ended: %+v", got)
	}
	w.now = before
	w.secondAttempt()
	if got := read(w.bob); len(got) != 0 {
		t.Fatalf("continued: %+v", got)
	}
}
