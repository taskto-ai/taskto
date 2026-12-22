package accountdeletion

import (
	"context"
	"encoding/json"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/knowledge"
	"taskto.ai/taskto/internal/legalholds"
	"taskto.ai/taskto/internal/retention"
)

func (w *world) holds() *legalholds.Service {
	w.t.Helper()
	holds := legalholds.New(w.db, legalholds.Sweeps{Audit: retention.Fixed(0), Apps: retention.Fixed(0)})
	w.kb.SetLegalHold(func(sp access.Space) (bool, error) {
		return holds.SpaceInForce(context.Background(), sp.ID, sp.Generation)
	})
	return holds
}

func (w *world) holdSpace(holds *legalholds.Service, ws, space int64) legalholds.Hold {
	w.t.Helper()
	ctx := context.Background()
	var gen int64
	if err := w.db.QueryRow(`SELECT generation FROM spaces WHERE id = ?`, space).Scan(&gen); err != nil {
		w.t.Fatal(err)
	}
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	h, err := holds.PlaceTx(ctx, tx, ws, w.bob, legalholds.Input{Kind: legalholds.KindSpace, SpaceID: &space, SpaceGeneration: &gen, Label: "Case 7"})
	if err != nil {
		w.t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		w.t.Fatal(err)
	}
	return h
}

func (w *world) holdAudit(holds *legalholds.Service) {
	w.t.Helper()
	ctx := context.Background()
	from := "2000-01-01T00:00:00.000Z"
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := holds.PlaceTx(ctx, tx, w.ws, w.bob, legalholds.Input{Kind: legalholds.KindAuditRange, From: &from, Label: "Case 7"}); err != nil {
		w.t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) release(holds *legalholds.Service, ws int64, h legalholds.Hold) {
	w.t.Helper()
	ctx := context.Background()
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := holds.ReleaseTx(ctx, tx, ws, w.bob, h.ID, nil); err != nil {
		w.t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) sharedSpace(ws int64, name string) access.Space {
	w.t.Helper()
	id := exec(w.t, w.db, `INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', ?)`, ws, name)
	return access.Space{ID: id, WorkspaceID: ws, Access: access.Write}
}

func (w *world) write(sp access.Space, name, who, email string) {
	w.t.Helper()
	if _, err := w.kb.Put(context.Background(), sp, name, []byte("# "+name+"\n"), "", knowledge.Author{Name: who, Email: email}, "Write "+name); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) purgedIn(ws int64) map[string]any {
	w.t.Helper()
	var details string
	if err := w.db.QueryRow(`SELECT details FROM audit_events WHERE action = 'account_purged' AND workspace_id = ?`, ws).Scan(&details); err != nil {
		w.t.Fatalf("the account_purged event of workspace %d: %v", ws, err)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(details), &got); err != nil {
		w.t.Fatal(err)
	}
	return got
}

func (w *world) authorsOf(sp access.Space, name string) map[string]bool {
	w.t.Helper()
	hist, err := w.kb.History(context.Background(), sp, name, "", 10)
	if err != nil {
		w.t.Fatal(err)
	}
	authors := map[string]bool{}
	for _, c := range hist.Commits {
		authors[c.Author.Email] = true
	}
	return authors
}

func TestAHoldNeverBlocksThePurgeOfAnAccount(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	holds := w.holds()
	hold := w.holdSpace(holds, w.ws, w.team.ID)
	w.holdAudit(holds)
	w.deleteAccount()

	if err := w.svc.Purge(ctx, w.leaver); err != nil {
		t.Fatalf("a legal hold blocked the purge: %v", err)
	}
	if n := w.count(`SELECT count(*) FROM users WHERE id = ?`, w.leaver); n != 0 {
		t.Fatal("the account remains")
	}
	if n := w.count(`SELECT count(*) FROM spaces WHERE id = ?`, w.private.ID); n != 0 {
		t.Fatal("the person's private space remains under a hold on a shared space")
	}
	if _, err := w.kb.Read(ctx, w.private, "diary.md", ""); err == nil {
		t.Fatal("the person's private documents remain under a hold on a shared space")
	}
	if authors := w.authorsOf(w.team, "minutes.md"); authors[leaverEmail] || !authors[knowledge.DeletedAuthorEmail] {
		t.Fatalf("the held space's history still names the person: %v", authors)
	}
	if found := w.everythingAbout(leaverEmail); len(found) != 0 {
		t.Fatalf("the person's address is still in %v", found)
	}
	if found := w.everythingAbout(leaverName); len(found) != 0 {
		t.Fatalf("the person's name is still in %v", found)
	}
	if found := w.everythingAbout("203.0.113.9"); len(found) != 0 {
		t.Fatalf("the person's client address is still in the held audit log: %v", found)
	}
	for _, name := range []string{"plan.md", "minutes.md"} {
		if _, err := w.kb.Read(ctx, w.team, name, ""); err != nil {
			t.Fatalf("the held space lost %s: %v", name, err)
		}
	}
	in, err := holds.SpaceInForce(ctx, w.team.ID, *hold.SpaceGeneration)
	if err != nil || !in {
		t.Fatalf("the hold is no longer in force after the purge: %v, %v", in, err)
	}
	if got := w.purgedIn(w.ws)["held_spaces_rewritten"]; got != float64(1) {
		t.Fatalf("held_spaces_rewritten = %v, want 1", got)
	}
}

func TestPurgeCountsOnlyTheHeldSpacesItRewroteInEachWorkspace(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	holds := w.holds()
	w.holdSpace(holds, w.ws, w.team.ID)

	unheld := w.sharedSpace(w.ws, "Unheld")
	w.write(unheld, "a.md", leaverName, leaverEmail)
	untouched := w.sharedSpace(w.ws, "Untouched")
	w.write(untouched, "b.md", "Bob", "bob@example.com")
	w.holdSpace(holds, w.ws, untouched.ID)
	released := w.sharedSpace(w.ws, "Released")
	w.write(released, "c.md", leaverName, leaverEmail)
	w.release(holds, w.ws, w.holdSpace(holds, w.ws, released.ID))

	left := exec(t, w.db, `INSERT INTO workspaces (name) VALUES ('Left')`)
	exec(t, w.db, `INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, left, w.bob)
	elsewhere := w.sharedSpace(left, "Elsewhere")
	w.write(elsewhere, "d.md", leaverName, leaverEmail)
	w.holdSpace(holds, left, elsewhere.ID)
	quiet := exec(t, w.db, `INSERT INTO workspaces (name) VALUES ('Quiet')`)
	exec(t, w.db, `INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, quiet, w.bob)

	w.deleteAccount()
	if err := w.svc.Purge(ctx, w.leaver); err != nil {
		t.Fatal(err)
	}

	home := w.purgedIn(w.ws)
	if home["held_spaces_rewritten"] != float64(1) {
		t.Errorf("held_spaces_rewritten in the person's workspace = %v, want 1 (only the team space)", home["held_spaces_rewritten"])
	}
	if home["documents_anonymized"] != float64(5) {
		t.Errorf("documents_anonymized = %v, want 5", home["documents_anonymized"])
	}
	if got := w.purgedIn(left); len(got) != 1 || got["held_spaces_rewritten"] != float64(1) {
		t.Errorf("the event in the workspace the person had left = %v, want only held_spaces_rewritten = 1", got)
	}
	if n := w.count(`SELECT count(*) FROM audit_events WHERE action = 'account_purged' AND workspace_id = ?`, quiet); n != 0 {
		t.Errorf("a workspace with no history of the person's got %d account_purged events", n)
	}
	for name, sp := range map[string]access.Space{"a.md": unheld, "c.md": released, "d.md": elsewhere} {
		if authors := w.authorsOf(sp, name); authors[leaverEmail] {
			t.Errorf("%s still names the person: %v", name, authors)
		}
	}
}

func TestAHeldRewriteIsCountedWhenTheHoldIsReleasedBeforeTheRetry(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	holds := w.holds()
	hold := w.holdSpace(holds, w.ws, w.team.ID)
	kb := &stopsAfterKB{Knowledge: w.kb, stop: true}
	w.svc.o.Knowledge = kb
	w.deleteAccount()

	if err := w.svc.Purge(ctx, w.leaver); err == nil {
		t.Fatal("the stopped rewrite was passed over")
	}
	w.release(holds, w.ws, hold)
	kb.stop = false
	if err := w.svc.Purge(ctx, w.leaver); err != nil {
		t.Fatal(err)
	}
	if got := w.purgedIn(w.ws)["held_spaces_rewritten"]; got != float64(1) {
		t.Fatalf("held_spaces_rewritten = %v, want 1: the rewrite was planned while the hold was in force", got)
	}
}

func TestAPurgeWithNoHoldCountsNoHeldSpace(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	w.holds()
	w.deleteAccount()
	if err := w.svc.Purge(ctx, w.leaver); err != nil {
		t.Fatal(err)
	}
	if got := w.purgedIn(w.ws)["held_spaces_rewritten"]; got != float64(0) {
		t.Fatalf("held_spaces_rewritten = %v, want 0", got)
	}
}

func TestAHeldRewriteInAWorkspaceDeletedSinceDoesNotStopThePurge(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	holds := w.holds()
	gone := exec(t, w.db, `INSERT INTO workspaces (name) VALUES ('Gone')`)
	exec(t, w.db, `INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, gone, w.bob)
	sp := w.sharedSpace(gone, "Gone")
	w.write(sp, "e.md", leaverName, leaverEmail)
	hold := w.holdSpace(holds, gone, sp.ID)
	kb := &stopsAfterKB{Knowledge: w.kb, stop: true}
	w.svc.o.Knowledge = kb
	w.deleteAccount()

	if err := w.svc.Purge(ctx, w.leaver); err == nil {
		t.Fatal("the stopped rewrite was passed over")
	}
	if n := w.count(`SELECT count(*) FROM purge_held_rewrites WHERE user_id = ? AND workspace_id = ?`, w.leaver, gone); n != 1 {
		t.Fatalf("fixture: %d held rewrites noted in the workspace, want 1", n)
	}
	w.release(holds, gone, hold)
	exec(t, w.db, `DELETE FROM workspaces WHERE id = ?`, gone)
	exec(t, w.db, `UPDATE workspaces SET created_at = '2020-01-01T00:00:00.000Z' WHERE id = ?`, w.ws)
	replacement := exec(t, w.db, `INSERT INTO workspaces (name, created_at) VALUES ('Replacement', '2030-01-01T00:00:00.000Z')`)
	if replacement != gone {
		t.Fatalf("fixture: the new workspace got id %d, not the deleted one's %d", replacement, gone)
	}
	kb.stop = false
	if err := w.svc.Purge(ctx, w.leaver); err != nil {
		t.Fatalf("a held rewrite in a workspace deleted since stopped the purge: %v", err)
	}
	if got := w.purgedIn(w.ws)["held_spaces_rewritten"]; got != float64(0) {
		t.Fatalf("held_spaces_rewritten = %v, want 0", got)
	}
	if n := w.count(`SELECT count(*) FROM audit_events WHERE action = 'account_purged' AND workspace_id = ?`, replacement); n != 0 {
		t.Fatal("a workspace that reused a deleted one's id got its held rewrite")
	}
}

func TestAHeldRewriteIsCountedAfterItsSpaceIsPurgedBeforeTheRetry(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	holds := w.holds()
	hold := w.holdSpace(holds, w.ws, w.team.ID)
	kb := &stopsAfterKB{Knowledge: w.kb, stop: true}
	w.svc.o.Knowledge = kb
	w.deleteAccount()

	if err := w.svc.Purge(ctx, w.leaver); err == nil {
		t.Fatal("the stopped rewrite was passed over")
	}
	w.release(holds, w.ws, hold)
	exec(t, w.db, `DELETE FROM purge_anonymized WHERE space_id = ?`, w.team.ID)
	exec(t, w.db, `DELETE FROM spaces WHERE id = ?`, w.team.ID)
	kb.stop = false
	if err := w.svc.Purge(ctx, w.leaver); err != nil {
		t.Fatal(err)
	}
	if got := w.purgedIn(w.ws)["held_spaces_rewritten"]; got != float64(1) {
		t.Fatalf("held_spaces_rewritten = %v, want 1: the space's purge took the purge's record of its held rewrite", got)
	}
}

func TestAPurgeWhoseRewritesPredateTheCountLeavesItOut(t *testing.T) {
	ctx := context.Background()
	w := newWorld(t)
	w.holds()
	w.deleteAccount()
	exec(t, w.db, `UPDATE account_deletions SET held_rewrites_unknown = 1 WHERE user_id = ?`, w.leaver)
	if err := w.svc.Purge(ctx, w.leaver); err != nil {
		t.Fatal(err)
	}
	if got, ok := w.purgedIn(w.ws)["held_spaces_rewritten"]; ok {
		t.Fatalf("held_spaces_rewritten = %v, want it left out as not measured", got)
	}
}
