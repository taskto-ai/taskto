package routines

import (
	"testing"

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
