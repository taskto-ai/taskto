package legalholds

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/recordstore"
	"taskto.ai/taskto/internal/retention"
)

var (
	releasedAt = time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)
	sweptAt    = releasedAt.Add(3 * day)
)

func (w *world) auditHold() Input {
	return Input{Kind: KindAuditRange, From: ptr("2026-01-01T00:00:00.000Z"), To: ptr("2026-12-01T00:00:00.000Z")}
}

func (w *world) event(ws int64, at time.Time, n int) {
	w.t.Helper()
	for i := 0; i < n; i++ {
		w.exec(`INSERT INTO audit_events (at, workspace_id, action) VALUES (?, ?, 'logout')`, retention.Stamp(at), ws)
	}
}

func (w *world) logouts() int64 {
	return w.scalar(`SELECT count(*) FROM audit_events WHERE action = 'logout'`)
}

func (w *world) pending() int64 {
	return w.scalar(`SELECT count(*) FROM legal_hold_releases WHERE ended_at IS NULL`)
}

func (w *world) previewOf(actor, id int64) ReleasePreview {
	w.t.Helper()
	p, err := w.svc.Preview(context.Background(), w.ws, actor, id)
	if err != nil {
		w.t.Fatal(err)
	}
	return p
}

func (w *world) releaseWith(ws, actor, id int64, r *Receipt) (Hold, error) {
	w.t.Helper()
	if r != nil {
		r = r.Shown(r.Counts)
	}
	return w.releaseAsShown(ws, actor, id, r)
}

func (w *world) releaseAsShown(ws, actor, id int64, r *Receipt) (Hold, error) {
	w.t.Helper()
	return inTx(w, func(tx *sql.Tx) (Hold, error) { return w.svc.ReleaseTx(context.Background(), tx, ws, actor, id, r) })
}

func (w *world) sweep(at time.Time) int64 {
	w.t.Helper()
	n, err := audit.Sweep(context.Background(), w.db, w.policy(&w.audit), at)
	if err != nil {
		w.t.Fatal(err)
	}
	return n
}

func (w *world) collection(space, generation int64) int64 {
	return w.scalar(`INSERT INTO record_collections (space_id, space_generation, name, version, declaration) VALUES (?, ?, 'bills', 1, '{}') RETURNING id`, space, generation)
}

func (w *world) deleted(collection int64, at time.Time, n int) {
	w.t.Helper()
	for i := 0; i < n; i++ {
		w.exec(`INSERT INTO records (collection_id, data, declared, deleted_at) VALUES (?, '{}', 1, ?)`, collection, retention.Stamp(at))
	}
}

func (w *world) records() int64 { return w.scalar(`SELECT count(*) FROM records`) }

func (w *world) purge() int {
	w.t.Helper()
	at := releasedAt.Add(400 * day)
	windows, err := retention.SpaceWindows(context.Background(), w.db)
	if err != nil {
		w.t.Fatal(err)
	}
	n, err := recordstore.PurgeDeleted(context.Background(), w.db, retention.Resolve(retention.Decision{Keep: w.apps}, windows, at), 1000)
	if err != nil {
		w.t.Fatal(err)
	}
	return n
}

func TestAReleaseThatWouldLetAuditEventsGoNeedsAPreviewReceipt(t *testing.T) {
	w := newWorld(t)
	h := w.place(w.ws, w.ann, w.auditHold())
	w.event(w.ws, releasedAt.Add(-31*day), 3)
	w.event(w.ws, releasedAt.Add(-29*day), 4)
	before := w.audited()

	_, err := w.releaseWith(w.ws, w.ann, h.ID, nil)
	wantCode(t, err, apierr.CodeLegalHoldReleaseConfirmationRequired)
	var api *apierr.Error
	if !errors.As(err, &api) || api.Params["audit_events"] != int64(3) || api.Params["deleted_records"] != int64(0) {
		t.Fatalf("params = %v", api.Params)
	}
	if w.audited() != before || w.pending() != 0 || w.scalar(`SELECT count(*) FROM legal_holds WHERE released_at IS NOT NULL`) != 0 {
		t.Fatal("a refused release changed something")
	}

	p := w.previewOf(w.ann, h.ID)
	if p.HoldID != h.ID || p.Receipt.Counts != (Counts{AuditEvents: 3}) {
		t.Fatalf("preview = %+v", p)
	}
	released, err := w.releaseWith(w.ws, w.ann, h.ID, &p.Receipt)
	if err != nil || released.ReleasedAt == nil {
		t.Fatalf("release = %+v, %v", released, err)
	}
	if w.audited() != before+1 {
		t.Fatal("the release recorded no audit event")
	}
	var details string
	if err := w.db.QueryRow(`SELECT details FROM audit_events WHERE action = 'legal_hold_released'`).Scan(&details); err != nil ||
		details != `{"audit_events":3,"deleted_records":0,"history_rows":0,"kind":"audit_range","publication_copies":0}` {
		t.Fatalf("details = %s, %v", details, err)
	}
	if strings.Contains(details, "Case") {
		t.Fatal("the audit event holds a label")
	}
}

func TestAReleaseThatWouldLetNothingGoNeedsNoReceipt(t *testing.T) {
	w := newWorld(t)
	h := w.place(w.ws, w.ann, w.auditHold())
	w.event(w.ws, releasedAt.Add(-29*day), 5)
	if _, err := w.releaseWith(w.ws, w.ann, h.ID, nil); err != nil {
		t.Fatal(err)
	}
	if w.pending() != 1 {
		t.Fatalf("%d pending releases", w.pending())
	}
	var bound string
	if err := w.db.QueryRow(`SELECT deleted_before FROM legal_hold_releases WHERE hold_id = ?`, h.ID).Scan(&bound); err != nil || bound != retention.Stamp(releasedAt.Add(-30*day)) {
		t.Fatalf("bound = %s, %v", bound, err)
	}
}

func TestAReleaseWhenTheRetentionIsOffLetsNothingGoAndRecordsNoBound(t *testing.T) {
	w := newWorld(t)
	w.audit = 0
	h := w.place(w.ws, w.ann, w.auditHold())
	w.event(w.ws, releasedAt.Add(-900*day), 5)
	if _, err := w.releaseWith(w.ws, w.ann, h.ID, nil); err != nil {
		t.Fatal(err)
	}
	if w.scalar(`SELECT count(*) FROM legal_hold_releases`) != 0 {
		t.Fatal("a bound was recorded for a retention that is off")
	}
}

func TestAReceiptIsBoundToTheAdminTheHoldAndTheCounts(t *testing.T) {
	w := newWorld(t)
	carol := w.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('carol@example.com', 'Carol', 'x') RETURNING id`)
	w.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, w.ws, carol)
	first := w.place(w.ws, w.ann, Input{Kind: KindAuditRange, From: ptr("2026-01-01T00:00:00.000Z"), To: ptr("2026-06-01T00:00:00.000Z")})
	second := w.place(w.ws, w.ann, Input{Kind: KindAuditRange, From: ptr("2026-06-01T00:00:00.000Z"), To: ptr("2026-12-01T00:00:00.000Z")})
	w.event(w.ws, time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC), 3)
	w.event(w.ws, time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC), 3)
	p := w.previewOf(w.ann, first.ID)
	if p.Receipt.Counts.AuditEvents != 3 {
		t.Fatalf("preview = %+v", p)
	}

	refused := func(who, id int64, r *Receipt) {
		t.Helper()
		_, err := w.releaseWith(w.ws, who, id, r)
		wantCode(t, err, apierr.CodeLegalHoldReleaseConfirmationRequired)
	}
	refused(carol, first.ID, &p.Receipt)
	refused(w.ann, second.ID, &p.Receipt)
	lower := p.Receipt
	lower.Counts.AuditEvents = 0
	refused(w.ann, first.ID, &lower)
	forged := p.Receipt
	forged.Counts.AuditEvents = 99
	refused(w.ann, first.ID, &forged)
	garbage := p.Receipt
	garbage.Receipt = strings.Repeat("ab", 32)
	refused(w.ann, first.ID, &garbage)
	notHex := p.Receipt
	notHex.Receipt = "zz"
	refused(w.ann, first.ID, &notHex)
	negative := Receipt{Counts: Counts{AuditEvents: -1}, Receipt: p.Receipt.Receipt}
	refused(w.ann, first.ID, &negative)

	if w.scalar(`SELECT count(*) FROM legal_holds WHERE released_at IS NOT NULL`) != 0 || w.pending() != 0 {
		t.Fatal("a receipt that doesn't hold released a hold")
	}
	if _, err := w.releaseWith(w.ws, w.ann, first.ID, &p.Receipt); err != nil {
		t.Fatal(err)
	}
}

func TestAReceiptCannotBeUsedTwice(t *testing.T) {
	w := newWorld(t)
	h := w.place(w.ws, w.ann, w.auditHold())
	w.event(w.ws, releasedAt.Add(-31*day), 3)
	p := w.previewOf(w.ann, h.ID)
	if _, err := w.releaseWith(w.ws, w.ann, h.ID, &p.Receipt); err != nil {
		t.Fatal(err)
	}
	_, err := w.releaseWith(w.ws, w.ann, h.ID, &p.Receipt)
	wantCode(t, err, apierr.CodeLegalHoldReleased)
	_, err = w.svc.Preview(context.Background(), w.ws, w.ann, h.ID)
	wantCode(t, err, apierr.CodeLegalHoldReleased)
	if w.scalar(`SELECT count(*) FROM audit_events WHERE action = 'legal_hold_released'`) != 1 || w.scalar(`SELECT count(*) FROM legal_hold_releases`) != 1 {
		t.Fatal("a second use of the receipt changed something")
	}
}

func TestACountThatGrewSincePreviewIsRefusedAndOneThatShrankIsNot(t *testing.T) {
	w := newWorld(t)
	h := w.place(w.ws, w.ann, w.auditHold())
	w.event(w.ws, releasedAt.Add(-31*day), 3)
	p := w.previewOf(w.ann, h.ID)
	w.event(w.ws, releasedAt.Add(-32*day), 1)
	_, err := w.releaseWith(w.ws, w.ann, h.ID, &p.Receipt)
	wantCode(t, err, apierr.CodeLegalHoldReleaseConfirmationRequired)

	w.exec(`DELETE FROM audit_events WHERE action = 'logout' AND id IN (SELECT id FROM audit_events WHERE action = 'logout' LIMIT 2)`)
	if _, err := w.releaseWith(w.ws, w.ann, h.ID, &p.Receipt); err != nil {
		t.Fatalf("a count that shrank: %v", err)
	}
}

func TestAnotherHoldStillCoveringTheEventsLetsNothingGo(t *testing.T) {
	w := newWorld(t)
	first := w.place(w.ws, w.ann, w.auditHold())
	second := w.place(w.ws, w.ann, w.auditHold())
	w.event(w.ws, releasedAt.Add(-31*day), 4)
	if p := w.previewOf(w.ann, first.ID); p.Receipt.Counts.Any() {
		t.Fatalf("preview counts what the other hold keeps: %+v", p)
	}
	if _, err := w.releaseWith(w.ws, w.ann, first.ID, nil); err != nil {
		t.Fatal(err)
	}
	if n := w.sweep(sweptAt); n != 0 || w.logouts() != 4 {
		t.Fatalf("swept %d with a hold still in force, %d left", n, w.logouts())
	}
	p := w.previewOf(w.ann, second.ID)
	if p.Receipt.Counts.AuditEvents != 4 {
		t.Fatalf("preview of the last hold = %+v", p)
	}
}

func TestTheFirstAuditSweepAfterAReleaseRemovesOnlyWhatTheReceiptCounted(t *testing.T) {
	w := newWorld(t)
	h := w.place(w.ws, w.ann, w.auditHold())
	w.event(w.ws, releasedAt.Add(-30*day-time.Millisecond), 2)
	w.event(w.ws, releasedAt.Add(-30*day), 1)
	p := w.previewOf(w.ann, h.ID)
	if p.Receipt.Counts.AuditEvents != 2 {
		t.Fatalf("preview = %+v", p)
	}
	if _, err := w.releaseWith(w.ws, w.ann, h.ID, &p.Receipt); err != nil {
		t.Fatal(err)
	}
	w.event(w.ws, sweptAt.Add(-30*day-time.Hour), 4)
	w.event(w.ws, sweptAt.Add(-time.Hour), 1)
	w.event(w.other, releasedAt.Add(-40*day), 1)

	n := w.sweep(sweptAt)
	if n != 3 {
		t.Fatalf("the first sweep removed %d: want the 2 the receipt counted and the other workspace's, not the one at the cutoff or the 4 that aged in after", n)
	}
	if w.pending() != 0 {
		t.Fatal("a sweep that ran to its end left the release pending")
	}
	if n := w.sweep(sweptAt); n != 5 || w.logouts() != 1 {
		t.Fatalf("the next sweep removed %d, %d left: it cuts at now", n, w.logouts())
	}
}

func TestAConfirmedCountOfZeroRemovesNothingThatAgedInAfterwards(t *testing.T) {
	w := newWorld(t)
	h := w.place(w.ws, w.ann, w.auditHold())
	if _, err := w.releaseWith(w.ws, w.ann, h.ID, nil); err != nil {
		t.Fatal(err)
	}
	w.event(w.ws, sweptAt.Add(-30*day-time.Hour), 3)
	if n := w.sweep(sweptAt); n != 0 {
		t.Fatalf("the first sweep removed %d", n)
	}
	if n := w.sweep(sweptAt); n != 3 {
		t.Fatalf("the sweep after it removed %d", n)
	}
}

func TestASweepThatStoppedBeforeItsEndResumesWithTheSameBoundAfterARestart(t *testing.T) {
	w := newWorld(t)
	h := w.place(w.ws, w.ann, w.auditHold())
	w.exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 5010)
		INSERT INTO audit_events (at, workspace_id, action) SELECT ?, ?, 'logout' FROM n`, retention.Stamp(releasedAt.Add(-40*day)), w.ws)
	p := w.previewOf(w.ann, h.ID)
	if p.Receipt.Counts.AuditEvents != 5010 {
		t.Fatalf("preview = %+v", p)
	}
	if _, err := w.releaseWith(w.ws, w.ann, h.ID, &p.Receipt); err != nil {
		t.Fatal(err)
	}
	w.event(w.ws, sweptAt.Add(-30*day-time.Hour), 7)

	real := w.policy(&w.audit)
	calls := 0
	n, err := audit.Sweep(context.Background(), w.db, func(c context.Context, q retention.Querier) (retention.Decision, error) {
		if calls++; calls > 1 {
			return retention.Decision{}, errors.New("the server stopped")
		}
		return real(c, q)
	}, sweptAt)
	if err == nil || n != 5000 {
		t.Fatalf("an interrupted sweep removed %d, %v", n, err)
	}
	if w.pending() != 1 {
		t.Fatal("a sweep that stopped before its end ended the release")
	}
	if n := w.sweep(sweptAt); n != 10 {
		t.Fatalf("the sweep after a restart removed %d: want the 10 left before the bound, not the 7 after it", n)
	}
	if w.pending() != 0 || w.logouts() != 7 {
		t.Fatalf("%d pending, %d events left", w.pending(), w.logouts())
	}
}

func TestAnAuditSweepThatRanToItsEndLeavesASpaceHoldsPendingReleaseUnended(t *testing.T) {
	w := newWorld(t)
	audit := w.place(w.ws, w.ann, w.auditHold())
	space := w.place(w.ws, w.ann, Input{Kind: KindSpace, SpaceID: &w.team, SpaceGeneration: &w.teamGen})
	for _, id := range []int64{audit.ID, space.ID} {
		if _, err := w.releaseWith(w.ws, w.ann, id, nil); err != nil {
			t.Fatal(err)
		}
	}
	if w.pending() != 2 {
		t.Fatalf("%d pending releases, want both", w.pending())
	}
	w.sweep(sweptAt)
	if w.scalar(`SELECT count(*) FROM legal_hold_releases WHERE hold_id = ? AND ended_at IS NOT NULL`, audit.ID) != 1 {
		t.Fatal("the audit sweep didn't end the audit hold's release")
	}
	if w.scalar(`SELECT count(*) FROM legal_hold_releases WHERE hold_id = ? AND ended_at IS NULL`, space.ID) != 1 {
		t.Fatal("an audit sweep ended a space hold's release")
	}
}

func TestOverlappingAuditHoldsReleasedInTurnLetTheSweepsRemoveNoMoreThanTheLastReceiptCounted(t *testing.T) {
	w := newWorld(t)
	first := w.place(w.ws, w.ann, w.auditHold())
	second := w.place(w.ws, w.ann, w.auditHold())
	firstRelease := w.now
	w.event(w.ws, firstRelease.Add(-40*day), 1)
	w.event(w.ws, firstRelease.Add(-28*day), 2)

	if _, err := w.releaseWith(w.ws, w.ann, first.ID, nil); err != nil {
		t.Fatal(err)
	}
	w.now = firstRelease.Add(3 * day)
	p := w.previewOf(w.ann, second.ID)
	if p.Receipt.Counts.AuditEvents != 3 {
		t.Fatalf("the last hold's preview counted %d: the first hold's pending bound must not hide what ages out before the second release", p.Receipt.Counts.AuditEvents)
	}
	if _, err := w.releaseWith(w.ws, w.ann, second.ID, &p.Receipt); err != nil {
		t.Fatal(err)
	}

	removed := w.sweep(w.now.Add(time.Hour)) + w.sweep(w.now.Add(time.Hour))
	if removed != p.Receipt.Counts.AuditEvents || w.logouts() != 0 {
		t.Fatalf("the sweeps removed %d, %d left: the receipt counted %d", removed, w.logouts(), p.Receipt.Counts.AuditEvents)
	}
}

func TestOverlappingSpaceHoldsReleasedInTurnLetThePurgeRemoveNoMoreThanTheLastReceiptCounted(t *testing.T) {
	w := newWorld(t)
	c := w.collection(w.team, w.teamGen)
	input := Input{Kind: KindSpace, SpaceID: &w.team, SpaceGeneration: &w.teamGen}
	first := w.place(w.ws, w.ann, input)
	second := w.place(w.ws, w.ann, input)
	firstRelease := w.now
	w.deleted(c, firstRelease.Add(-100*day), 1)
	w.deleted(c, firstRelease.Add(-88*day), 2)

	if _, err := w.releaseWith(w.ws, w.ann, first.ID, nil); err != nil {
		t.Fatal(err)
	}
	w.now = firstRelease.Add(3 * day)
	p := w.previewOf(w.ann, second.ID)
	if p.Receipt.Counts.DeletedRecords != 3 {
		t.Fatalf("the last hold's preview counted %d deleted records: the first hold's pending bound must not hide what ages out before the second release", p.Receipt.Counts.DeletedRecords)
	}
	if _, err := w.releaseWith(w.ws, w.ann, second.ID, &p.Receipt); err != nil {
		t.Fatal(err)
	}

	removed := int64(w.purge())
	if err := retention.EndReleases(context.Background(), w.db, retention.KindSpaceHold, w.now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	removed += int64(w.purge())
	if removed != p.Receipt.Counts.DeletedRecords || w.records() != 0 {
		t.Fatalf("the purges removed %d, %d left: the receipt counted %d", removed, w.records(), p.Receipt.Counts.DeletedRecords)
	}
}

func TestAReceiptIsBoundToTheHoldsPlacementTimeAndGeneration(t *testing.T) {
	w := newWorld(t)
	h := w.place(w.ws, w.ann, Input{Kind: KindSpace, SpaceID: &w.team, SpaceGeneration: &w.teamGen})
	counts := Counts{DeletedRecords: 3}
	r := w.svc.issue(w.ann, w.ws, h, counts)
	if !w.svc.receiptHolds(w.ann, w.ws, h, r.Shown(counts), counts) {
		t.Fatal("a receipt doesn't hold for the hold it was issued for")
	}
	placed := h
	placed.PlacedAt = "2026-01-01T00:00:00.000Z"
	if w.svc.receiptHolds(w.ann, w.ws, placed, r.Shown(counts), counts) {
		t.Fatal("a receipt holds for a hold placed at another time")
	}
	generation := *h.SpaceGeneration + 1
	regenerated := h
	regenerated.SpaceGeneration = &generation
	if w.svc.receiptHolds(w.ann, w.ws, regenerated, r.Shown(counts), counts) {
		t.Fatal("a receipt holds for a hold on another generation of the space")
	}
}

func TestAPreviewWithoutTheServerKeyIsUnavailable(t *testing.T) {
	w := newWorld(t)
	h := w.place(w.ws, w.ann, w.auditHold())
	keyless := New(w.db, Sweeps{Audit: w.policy(&w.audit), Apps: w.policy(&w.apps)}).WithClock(func() time.Time { return w.now })
	_, err := keyless.Preview(context.Background(), w.ws, w.ann, h.ID)
	wantCode(t, err, apierr.CodeLegalHoldReleaseUnavailable)
}

func TestASweepThatBeganBeforeTheReleaseDoesNotEndIt(t *testing.T) {
	w := newWorld(t)
	h := w.place(w.ws, w.ann, w.auditHold())
	if _, err := w.releaseWith(w.ws, w.ann, h.ID, nil); err != nil {
		t.Fatal(err)
	}
	w.sweep(releasedAt.Add(-time.Minute))
	if w.pending() != 1 {
		t.Fatal("a sweep with a moment before the release ended it")
	}
}

func TestASpaceReleaseCountsDeletedRecordsAndHistoryAndBoundsTheFirstPurge(t *testing.T) {
	w := newWorld(t)
	c := w.collection(w.team, w.teamGen)
	free := w.collection(w.foreign, w.scalar(`SELECT generation FROM spaces WHERE id = ?`, w.foreign))
	h := w.place(w.ws, w.ann, Input{Kind: KindSpace, SpaceID: &w.team, SpaceGeneration: &w.teamGen})
	w.deleted(c, releasedAt.Add(-91*day), 3)
	w.deleted(c, releasedAt.Add(-89*day), 2)
	w.deleted(free, releasedAt.Add(-91*day), 1)
	big := w.scalar(`INSERT INTO records (collection_id, data, declared, version) VALUES (?, '{}', 1, ?) RETURNING id`, c, recordstore.MaxRevisions+2)
	w.exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 5)
		INSERT INTO record_history (record_id, collection_id, op, data, version, via) SELECT ?, ?, 'update', '{}', i, 'app' FROM n`, big, c)

	_, err := w.releaseWith(w.ws, w.ann, h.ID, nil)
	wantCode(t, err, apierr.CodeLegalHoldReleaseConfirmationRequired)
	p := w.previewOf(w.ann, h.ID)
	if p.Receipt.Counts != (Counts{DeletedRecords: 3, HistoryRows: 2}) {
		t.Fatalf("preview = %+v", p)
	}
	if _, err := w.releaseWith(w.ws, w.ann, h.ID, &p.Receipt); err != nil {
		t.Fatal(err)
	}
	w.deleted(c, releasedAt.Add(-90*day+time.Hour), 4)

	if n := w.purge(); n != 4 {
		t.Fatalf("the first purge removed %d: want the 3 the receipt counted and the other space's, not the 2 inside the window or the 4 that aged in after", n)
	}
	if err := retention.EndReleases(context.Background(), w.db, retention.KindSpaceHold, releasedAt.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if n := w.purge(); n != 6 || w.records() != 1 {
		t.Fatalf("the next purge removed %d, %d records left", n, w.records())
	}
}

func TestASpacesOwnShorterWindowSetsWhatAReleaseCounts(t *testing.T) {
	w := newWorld(t)
	c := w.collection(w.team, w.teamGen)
	h := w.place(w.ws, w.ann, Input{Kind: KindSpace, SpaceID: &w.team, SpaceGeneration: &w.teamGen})
	w.deleted(c, releasedAt.Add(-8*day), 3)
	w.deleted(c, releasedAt.Add(-6*day), 2)
	if p := w.previewOf(w.ann, h.ID); p.Receipt.Counts.Any() {
		t.Fatalf("preview with the server's window = %+v", p)
	}
	w.exec(`INSERT INTO space_retention (space_id, workspace_id, space_generation, keep_days, version, updated_at) VALUES (?, ?, ?, 7, 1, ?)`,
		w.team, w.ws, w.teamGen, retention.Stamp(releasedAt))
	p := w.previewOf(w.ann, h.ID)
	if p.Receipt.Counts != (Counts{DeletedRecords: 3}) {
		t.Fatalf("preview with the space's window = %+v", p)
	}
	if _, err := w.releaseWith(w.ws, w.ann, h.ID, &p.Receipt); err != nil {
		t.Fatal(err)
	}
	var bound string
	if err := w.db.QueryRow(`SELECT deleted_before FROM legal_hold_releases WHERE hold_id = ?`, h.ID).Scan(&bound); err != nil || bound != retention.Stamp(releasedAt.Add(-7*day)) {
		t.Fatalf("bound = %s, %v", bound, err)
	}
}

func TestACrossWorkspaceOrMemberPreviewAndReleaseAreRefused(t *testing.T) {
	w := newWorld(t)
	h := w.place(w.ws, w.ann, w.auditHold())
	w.event(w.ws, releasedAt.Add(-31*day), 3)
	p := w.previewOf(w.ann, h.ID)
	before := w.audited()

	_, err := w.svc.Preview(context.Background(), w.ws, w.bob, h.ID)
	wantCode(t, err, apierr.CodeAdminOnly)
	_, err = w.svc.Preview(context.Background(), w.other, w.ann, h.ID)
	wantCode(t, err, apierr.CodeLegalHoldNotFound)
	_, err = w.svc.Preview(context.Background(), w.ws, w.ann, h.ID+99)
	wantCode(t, err, apierr.CodeLegalHoldNotFound)
	_, err = w.releaseWith(w.ws, w.bob, h.ID, &p.Receipt)
	wantCode(t, err, apierr.CodeAdminOnly)
	_, err = w.releaseWith(w.other, w.ann, h.ID, &p.Receipt)
	wantCode(t, err, apierr.CodeLegalHoldNotFound)
	if w.audited() != before || w.pending() != 0 || w.scalar(`SELECT count(*) FROM legal_holds WHERE released_at IS NOT NULL`) != 0 {
		t.Fatal("a refused request changed something")
	}
}

func TestAReleaseRowCannotBeReplacedDeletedOrRewritten(t *testing.T) {
	w := newWorld(t)
	h := w.place(w.ws, w.ann, w.auditHold())
	if _, err := w.releaseWith(w.ws, w.ann, h.ID, nil); err != nil {
		t.Fatal(err)
	}
	asOf := retention.Stamp(releasedAt)
	if _, err := w.db.Exec(`INSERT OR REPLACE INTO legal_hold_releases (hold_id, workspace_id, as_of, deleted_before) VALUES (?, ?, ?, ?)`, h.ID, w.ws, asOf, asOf); err == nil {
		t.Fatal("a release row was replaced")
	}
	if _, err := w.db.Exec(`DELETE FROM legal_hold_releases WHERE hold_id = ?`, h.ID); err == nil {
		t.Fatal("a release row was deleted")
	}
	for _, rewrite := range []string{
		`UPDATE legal_hold_releases SET deleted_before = '2000-01-01T00:00:00.000Z'`,
		`UPDATE legal_hold_releases SET as_of = '2000-01-01T00:00:00.000Z'`,
		`UPDATE legal_hold_releases SET ended_at = NULL`,
		`UPDATE legal_hold_releases SET workspace_id = 99`,
		`UPDATE legal_hold_releases SET ended_at = '2000-01-01T00:00:00.000Z'`,
	} {
		if _, err := w.db.Exec(rewrite); err == nil {
			t.Fatalf("%s was accepted", rewrite)
		}
	}
	w.exec(`UPDATE legal_hold_releases SET ended_at = ?`, asOf)
	if _, err := w.db.Exec(`UPDATE legal_hold_releases SET ended_at = '2027-01-01T00:00:00.000Z'`); err == nil {
		t.Fatal("an end was written twice")
	}
	if w.scalar(`SELECT count(*) FROM legal_hold_releases`) != 1 {
		t.Fatal("the release row is gone")
	}
}

func TestAReleaseRowBelongsToAReleasedHoldOfItsWorkspaceAtTheMomentOfItsRelease(t *testing.T) {
	w := newWorld(t)
	h := w.place(w.ws, w.ann, w.auditHold())
	asOf := retention.Stamp(releasedAt)
	insert := func(hold, ws int64, as, ended any) error {
		_, err := w.db.Exec(`INSERT INTO legal_hold_releases (hold_id, workspace_id, as_of, deleted_before, ended_at) VALUES (?, ?, ?, ?, ?)`, hold, ws, as, as, ended)
		return err
	}
	if insert(h.ID, w.ws, asOf, nil) == nil {
		t.Fatal("a row for a hold in force was accepted")
	}
	if _, err := w.releaseWith(w.ws, w.ann, h.ID, nil); err != nil {
		t.Fatal(err)
	}
	other := w.place(w.ws, w.ann, w.auditHold())
	w.now = w.now.Add(time.Hour)
	if _, err := w.releaseWith(w.ws, w.ann, other.ID, nil); err != nil {
		t.Fatal(err)
	}
	if insert(other.ID, w.other, retention.Stamp(w.now), nil) == nil {
		t.Fatal("a row of another workspace was accepted")
	}
	if insert(9999, w.ws, asOf, nil) == nil {
		t.Fatal("a row for no hold was accepted")
	}
}

func TestDeletingAWorkspaceRemovesItsReleaseRows(t *testing.T) {
	w := newWorld(t)
	h := w.place(w.other, w.ann, w.auditHold())
	if _, err := w.releaseWith(w.other, w.ann, h.ID, nil); err != nil {
		t.Fatal(err)
	}
	w.exec(`DELETE FROM workspaces WHERE id = ?`, w.other)
	if w.scalar(`SELECT count(*) FROM legal_hold_releases`) != 0 {
		t.Fatal("a release row outlived its workspace")
	}
}

func TestAReleaseIsRefusedUnlessTheCountsItShowedAreTheReceipts(t *testing.T) {
	w := newWorld(t)
	h := w.place(w.ws, w.ann, w.auditHold())
	w.event(w.ws, releasedAt.Add(-31*day), 3)
	p := w.previewOf(w.ann, h.ID)
	before := w.audited()
	for name, r := range map[string]*Receipt{
		"no counts shown":    &p.Receipt,
		"fewer counts shown": p.Receipt.Shown(Counts{}),
		"other counts shown": p.Receipt.Shown(Counts{AuditEvents: 3, PublicationCopies: 1}),
	} {
		_, err := w.releaseAsShown(w.ws, w.ann, h.ID, r)
		wantCode(t, err, apierr.CodeLegalHoldReleaseConfirmationRequired)
		if w.audited() != before || w.logouts() != 3 || w.scalar(`SELECT count(*) FROM legal_holds WHERE released_at IS NOT NULL`) != 0 {
			t.Fatalf("%s: a refused release changed something", name)
		}
	}
	if _, err := w.releaseAsShown(w.ws, w.ann, h.ID, p.Receipt.Shown(p.Receipt.Counts)); err != nil {
		t.Fatal(err)
	}
}
