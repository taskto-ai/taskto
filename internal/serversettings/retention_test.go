package serversettings

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"taskto.ai/taskto/internal/retention"
)

var savedAt = time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)

func (w *world) auditEventsAt(at time.Time, n int) {
	w.t.Helper()
	for i := 0; i < n; i++ {
		w.exec(`INSERT INTO audit_events (at, action) VALUES (?, 'logout')`, retention.Stamp(at))
	}
}

func (w *world) transitions() int { return w.count(`SELECT count(*) FROM retention_transitions`) }

func (w *world) deletedRecords(at time.Time, n int) {
	w.t.Helper()
	space := w.exec(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', 'S')`, w.setup)
	app := w.exec(`INSERT INTO apps (space_id, name, definition) VALUES (?, 'A', '{}')`, space)
	for i := 0; i < n; i++ {
		w.exec(`INSERT INTO records (collection_id, data, declared, deleted_at, deleted_via) SELECT c.id, '{}', c.version, ?, 'app' FROM record_collections c WHERE c.app_id = ? AND c.name = 'records'`, retention.Stamp(at), app)
	}
}

func (w *world) preview(s *Service, changes ...Change) Impact {
	w.t.Helper()
	got, err := s.Impact(context.Background(), w.op, changes)
	if err != nil {
		w.t.Fatal(err)
	}
	return got
}

func receiptOf(t *testing.T, im Impact, setting string) Receipt {
	t.Helper()
	for _, r := range im.Receipts {
		if r.Setting == setting {
			return r
		}
	}
	t.Fatalf("no receipt for %s in %+v", setting, im.Receipts)
	return Receipt{}
}

func wantReceiptRefusal(t *testing.T, err error, setting string, count int64) {
	t.Helper()
	var e *Error
	if !errors.As(err, &e) || e.Kind != KindReceipt || e.Setting != setting || e.Count != count {
		t.Fatalf("got %v, want a receipt refusal of %s at %d", err, setting, count)
	}
}

type unchanged struct{ rows, events, transitions int }

func (w *world) snapshot() unchanged {
	return unchanged{w.rows(), w.events(), w.transitions()}
}

func (w *world) wantUnchanged(was unchanged) {
	w.t.Helper()
	if now := w.snapshot(); now != was {
		w.t.Fatalf("a refused change wrote: %+v, was %+v", now, was)
	}
}

func TestARaisedRetentionNeedsNoReceiptAndNeitherDoesTheSameOrOff(t *testing.T) {
	ctx := context.Background()
	for name, batch := range map[string][]Change{
		"audit raised":         {Set("audit_retention", "730")},
		"audit to off":         {Set("audit_retention", "off")},
		"records raised":       {Set("app_deleted_retention", "180")},
		"records to off":       {Set("app_deleted_retention", "off")},
		"the grace raised":     {Set("account_deletion_days", "30")},
		"the same value again": {Set("account_deletion_days", "14")},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			s := w.production(host(t, nil, nil))
			if err := s.Update(ctx, w.op, batch); err != nil {
				t.Fatal(err)
			}
			if w.transitions() != 0 {
				t.Fatal("a raise recorded a transition")
			}
		})
	}
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	if err := s.Update(ctx, w.op, []Change{Set("audit_retention", "off")}); err != nil {
		t.Fatal(err)
	}
	if got := w.preview(s, Set("audit_retention", "off")); len(got.Receipts) != 0 || len(got.Removals) != 0 {
		t.Fatalf("a retention that is already off was previewed with %+v", got)
	}
}

func TestALoweredRetentionIsRefusedUnlessTheReceiptIsOfThatPreview(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	ctx := context.Background()
	w.auditEventsAt(savedAt.Add(-40*day), 3)
	w.auditEventsAt(savedAt.Add(-5*day), 2)
	w.deletedRecords(savedAt.Add(-40*day), 2)
	lower := []Change{Set("audit_retention", "30")}
	good := receiptOf(t, w.preview(s, lower...), "audit_retention")
	if good.Count != 3 {
		t.Fatalf("the preview counted %d, want 3", good.Count)
	}
	other := receiptOf(t, w.preview(s, Set("audit_retention", "7")), "audit_retention")
	records := receiptOf(t, w.preview(s, Set("app_deleted_retention", "30")), "app_deleted_retention")
	asOther := s.IssueReceipt(w.admin, "audit_retention", "365", "30", 3)
	smaller, bigger := good, good
	smaller.Count--
	bigger.Count++
	relabelled := records
	relabelled.Setting = "audit_retention"

	for _, receipts := range map[string][]Receipt{
		"none":                         nil,
		"a receipt of another value":   {other},
		"a receipt of another setting": {records},
		"another setting's relabelled": {relabelled},
		"another operator's receipt":   {asOther},
		"a lower count than issued":    {smaller},
		"a higher count than issued":   {bigger},
		"an empty receipt":             {{Setting: "audit_retention", Count: 3}},
	} {
		was := w.snapshot()
		_, err := s.ApplyReceipts(ctx, w.op, lower, receipts)
		wantReceiptRefusal(t, err, "audit_retention", 3)
		w.wantUnchanged(was)
	}

	was := w.snapshot()
	wantReceiptRefusal(t, s.Update(ctx, w.op, lower), "audit_retention", 3)
	_, err := s.Apply(ctx, w.op, lower)
	wantReceiptRefusal(t, err, "audit_retention", 3)
	w.wantUnchanged(was)

	if _, err := s.ApplyReceipts(ctx, w.op, lower, []Receipt{good}); err != nil {
		t.Fatal(err)
	}
	if w.events() != 1 || w.transitions() != 1 {
		t.Fatalf("%d events and %d transitions after the confirmed change", w.events(), w.transitions())
	}
	var details string
	if err := w.db.QueryRow(`SELECT details FROM audit_events WHERE action = 'server_setting_changed'`).Scan(&details); err != nil {
		t.Fatal(err)
	}
	var d map[string]any
	_ = json.Unmarshal([]byte(details), &d)
	if d["from"] != "365" || d["to"] != "30" || len(d) != 4 {
		t.Fatalf("the event: %v", d)
	}
}

func TestEveryEntryPointRefusesALoweringWithoutAReceipt(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	ctx := context.Background()
	lower := []Change{Set("app_deleted_retention", "7")}
	was := w.snapshot()
	tx, err := w.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	_, _, err = s.ApplyProven(ctx, tx, w.op, lower, Proof{})
	wantReceiptRefusal(t, err, "app_deleted_retention", 0)
	_ = tx.Rollback()
	wantReceiptRefusal(t, s.Update(ctx, w.op, lower), "app_deleted_retention", 0)
	w.wantUnchanged(was)
}

func TestAReceiptCountOfZeroIsStillAReceipt(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	ctx := context.Background()
	lower := []Change{Set("audit_retention", "30")}
	wantReceiptRefusal(t, s.Update(ctx, w.op, lower), "audit_retention", 0)
	zero := receiptOf(t, w.preview(s, lower...), "audit_retention")
	if zero.Count != 0 {
		t.Fatalf("counted %d", zero.Count)
	}
	if _, err := s.ApplyReceipts(ctx, w.op, lower, []Receipt{zero}); err != nil {
		t.Fatal(err)
	}
}

func TestAReceiptIsRefusedOnceWhatItCountedHasGrownOrItsBeforeValueMoved(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	ctx := context.Background()
	w.auditEventsAt(savedAt.Add(-40*day), 2)
	lower := []Change{Set("audit_retention", "30")}
	r := receiptOf(t, w.preview(s, lower...), "audit_retention")

	w.auditEventsAt(savedAt.Add(-40*day), 1)
	was := w.snapshot()
	_, err := s.ApplyReceipts(ctx, w.op, lower, []Receipt{r})
	wantReceiptRefusal(t, err, "audit_retention", 3)
	w.wantUnchanged(was)

	fresh := receiptOf(t, w.preview(s, lower...), "audit_retention")
	if err := s.Update(ctx, w.op, []Change{Set("audit_retention", "400")}); err != nil {
		t.Fatal(err)
	}
	was = w.snapshot()
	_, err = s.ApplyReceipts(ctx, w.op, lower, []Receipt{fresh})
	wantReceiptRefusal(t, err, "audit_retention", 3)
	w.wantUnchanged(was)
}

func TestABatchNeedsTheReceiptOfEveryRetentionItShortens(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	ctx := context.Background()
	batch := []Change{Set("audit_retention", "30"), Set("app_deleted_retention", "30"), Set("account_deletion_days", "3"), Set("push_contact", "mailto:a@example.org")}
	im := w.preview(s, batch...)
	if len(im.Receipts) != 3 || len(im.Removals) != 3 {
		t.Fatalf("%+v", im)
	}
	units := map[string]string{}
	for _, r := range im.Removals {
		units[r.Setting] = r.Unit
		if r.Setting == "account_deletion_days" && r.Count != 0 {
			t.Fatalf("a shorter grace moves %d accounts, want none: waiting accounts keep their date", r.Count)
		}
	}
	if units["audit_retention"] != UnitAuditEvents || units["app_deleted_retention"] != UnitAppRecords || units["account_deletion_days"] != UnitAccounts {
		t.Fatalf("%v", units)
	}
	was := w.snapshot()
	for _, missing := range []string{"audit_retention", "app_deleted_retention", "account_deletion_days"} {
		var some []Receipt
		for _, r := range im.Receipts {
			if r.Setting != missing {
				some = append(some, r)
			}
		}
		_, err := s.ApplyReceipts(ctx, w.op, batch, some)
		wantReceiptRefusal(t, err, missing, 0)
		w.wantUnchanged(was)
	}
	if _, err := s.ApplyReceipts(ctx, w.op, batch, im.Receipts); err != nil {
		t.Fatal(err)
	}
	if w.events() != 4 || w.transitions() != 2 {
		t.Fatalf("%d events, %d transitions: the grace has no cleanup to bound", w.events(), w.transitions())
	}
}

func TestClearingASavedRetentionToAShorterDefaultNeedsAReceiptAndALongerOneNone(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	ctx := context.Background()
	setup := []Change{Set("audit_retention", "730"), Set("app_deleted_retention", "30")}
	if _, err := s.ApplyReceipts(ctx, w.op, setup, w.preview(s, setup...).Receipts); err != nil {
		t.Fatal(err)
	}
	wantReceiptRefusal(t, s.Update(ctx, w.op, []Change{Clear("audit_retention")}), "audit_retention", 0)
	if err := s.Update(ctx, w.op, []Change{Clear("app_deleted_retention")}); err != nil {
		t.Fatalf("clearing 30 days to the default of 90: %v", err)
	}
}

func TestARetentionTheHostPinsIsRefusedBeforeAnyReceipt(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, []string{"-audit-retention", "30", "-app-deleted-retention", "30", "-account-deletion-days", "30"}, nil))
	for _, name := range []string{"audit_retention", "app_deleted_retention", "account_deletion_days"} {
		wantKind(t, s.Update(context.Background(), w.op, []Change{Set(name, "5")}), KindPinned)
		if _, err := s.Impact(context.Background(), w.op, []Change{Set(name, "5")}); err == nil {
			t.Errorf("%s: the preview of a pinned setting was answered", name)
		}
	}
}

func TestASavedRetentionStaysInEffectWhileAnotherSavedValueBreaksTheCombination(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	ctx := context.Background()
	w.lowered(s, Set("audit_retention", "30"))
	policy := s.Policy("audit_retention")
	keepNow := func() time.Duration {
		d, err := policy(ctx, w.db)
		if err != nil {
			t.Fatal(err)
		}
		return d.Keep
	}
	if keepNow() != 30*day {
		t.Fatalf("the confirmed retention isn't in effect: %v", keepNow())
	}
	w.exec(`INSERT INTO server_settings (name, value, updated_at) VALUES ('smtp_host', 'mail.example.org', 'x')`)
	if got := find(t, s, "audit_retention"); got.Value != "30" || got.SavedIgnored {
		t.Fatalf("the saved retention of a combination that fails is not in effect: %+v", got)
	}
	if keepNow() != 30*day {
		t.Fatalf("the sweep fell back to the default while another saved value broke the combination: %v", keepNow())
	}
	fix := []Change{Set("smtp_from", "taskto@example.org")}
	if err := s.Update(ctx, w.op, fix); err != nil {
		t.Fatalf("healing the combination changes no retention and needs no receipt: %v", err)
	}
	if keepNow() != 30*day {
		t.Fatalf("healing the combination moved the retention: %v", keepNow())
	}
}

func TestTheGraceOfAnAccountAlreadyWaitingIsNotMoved(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	ctx := context.Background()
	w.exec(`INSERT INTO account_deletions (user_id, requested_at, purge_at) VALUES (?, '2026-12-01T00:00:00.000Z', '2026-12-15T00:00:00.000Z')`, w.member)
	lower := []Change{Set("account_deletion_days", "1")}
	im := w.preview(s, lower...)
	if _, err := s.ApplyReceipts(ctx, w.op, lower, im.Receipts); err != nil {
		t.Fatal(err)
	}
	var purge string
	if err := w.db.QueryRow(`SELECT purge_at FROM account_deletions WHERE user_id = ?`, w.member).Scan(&purge); err != nil || purge != "2026-12-15T00:00:00.000Z" {
		t.Fatalf("the waiting account's date is %q, %v", purge, err)
	}
}

func TestEachKindOfRemovalIsCountedFromItsOwnTable(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	w.auditEventsAt(savedAt.Add(-40*day), 3)
	w.auditEventsAt(savedAt.Add(-35*day), 1)
	w.auditEventsAt(savedAt.Add(-5*day), 4)
	w.deletedRecords(savedAt.Add(-40*day), 2)
	w.deletedRecords(savedAt.Add(-5*day), 5)
	got := w.preview(s, Set("audit_retention", "30"), Set("app_deleted_retention", "30"))
	counts := map[string]int64{}
	for _, r := range got.Removals {
		counts[r.Setting] = r.Count
	}
	if counts["audit_retention"] != 4 || counts["app_deleted_retention"] != 2 {
		t.Fatalf("%v", counts)
	}
	raw, _ := json.Marshal(got.Removals)
	var generic []map[string]any
	_ = json.Unmarshal(raw, &generic)
	for _, item := range generic {
		if len(item) != 3 {
			t.Fatalf("a removal says more than its setting, unit and count: %v", item)
		}
	}
}

func TestTheGraceReaderSeesASavedRowBeforeAnySubscriberRan(t *testing.T) {
	w := newWorld(t)
	s := w.production(host(t, nil, nil))
	read := func() time.Duration {
		d, err := s.GraceReader()(context.Background(), w.db)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	if read() != 14*day {
		t.Fatalf("the default grace is %v", read())
	}
	w.exec(`INSERT INTO server_settings (name, value, updated_at) VALUES ('account_deletion_days', '30', 'x')`)
	if read() != 30*day {
		t.Fatalf("the reader gave %v for a saved 30 days", read())
	}
}
