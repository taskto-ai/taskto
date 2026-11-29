package apps

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/apierr"
)

func TestARevocationDuringTheReadIsSeenByBothRoutes(t *testing.T) {
	for name, read := range map[string]func(x *sourceWorld) map[string]any{
		"surface": func(x *sourceWorld) map[string]any { return x.surfaceValues(x.bob, x.shared, x.app) },
		"values":  func(x *sourceWorld) map[string]any { return x.values(x.bob, x.shared, x.app) },
	} {
		t.Run(name, func(t *testing.T) {
			x := newSourceWorld(t)
			req := x.approved(x.app)
			expect(t, x.publishTry(x.alice, x.shared, x.app), http.StatusOK)
			revoked := false
			x.onRead = func() {
				expect(t, x.decide(x.owner, x.ws, req.ID, "revoke"), http.StatusOK)
				revoked = true
			}
			slot := usage(t, read(x))
			if !revoked {
				t.Fatal("the revocation did not happen during the read")
			}
			if slot[UnavailableKey] != true || slot["used_bytes"] != nil {
				t.Fatalf("values released after a committed revocation: %v", slot)
			}
		})
	}
}

func TestAMemberRemovedDuringTheReadGetsNoValues(t *testing.T) {
	for name, path := range map[string]string{"surface": "/surface", "values": "/data-sources/values"} {
		t.Run(name, func(t *testing.T) {
			x := newSourceWorld(t)
			x.approved(x.app)
			expect(t, x.publishTry(x.alice, x.shared, x.app), http.StatusOK)
			x.onRead = func() {
				if _, err := x.e.db.Exec(`DELETE FROM space_members WHERE space_id = ? AND user_id = ?`, x.shared.ID, x.bob.id); err != nil {
					t.Error(err)
				}
			}
			if rec := x.bob.do(http.MethodGet, appPath(x.shared, x.app.ID, path), nil); rec.Code != http.StatusNotFound {
				t.Fatalf("after the member was removed during the read: status %d: %s", rec.Code, rec.Body)
			}
		})
	}
}

func TestARecordActionAnswersNothingToAMemberRemovedDuringItsSourceRead(t *testing.T) {
	x := newSourceWorld(t)
	x.approved(x.app)
	expect(t, x.publishTry(x.alice, x.shared, x.app), http.StatusOK)
	x.onRead = func() {
		if _, err := x.e.db.Exec(`DELETE FROM space_members WHERE space_id = ? AND user_id = ?`, x.shared.ID, x.alice.id); err != nil {
			t.Error(err)
		}
	}
	rec := x.alice.do(http.MethodPost, appPath(x.shared, x.app.ID, "/actions"), action(x.app, "add_expense", map[string]any{"description": "Lunch", "amount": "12.25"}))
	if rec.Code != http.StatusNotFound || strings.Contains(rec.Body.String(), "Lunch") {
		t.Fatalf("an action whose member was removed during the source read: status %d: %s", rec.Code, rec.Body)
	}
}

func TestAnOperationKeyedActionWhoseMemberWasRemovedDuringTheSourceReadGetsOnlyItsReceipt(t *testing.T) {
	x := newSourceWorld(t)
	x.approved(x.app)
	expect(t, x.publishTry(x.alice, x.shared, x.app), http.StatusOK)
	live := x.view(x.alice, x.shared, x.app).Live.Number
	x.onRead = func() {
		if _, err := x.e.db.Exec(`DELETE FROM space_members WHERE space_id = ? AND user_id = ?`, x.shared.ID, x.alice.id); err != nil {
			t.Error(err)
		}
	}
	act := action(x.app, "add_expense", map[string]any{"description": "Lunch", "amount": "12.25"})
	act.Operation = "op-source-recheck-0001"
	act.Release = &live
	rec := x.alice.do(http.MethodPost, appPath(x.shared, x.app.ID, "/actions"), act)
	if rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Fatalf("a committed operation whose member was removed during the source read: status %d: %s, want its empty receipt", rec.Code, rec.Body)
	}
	if n := x.count(`SELECT COUNT(*) FROM app_operations WHERE operation = ?`, act.Operation); n != 1 {
		t.Fatalf("the operation's receipt was written %d times", n)
	}
}

func TestTheApprovalQueueAsksTheCallersRoleInItsSnapshot(t *testing.T) {
	x := newSourceWorld(t)
	x.mustRequest(x.alice, x.shared, x.app)
	x.e.dbHooks.BeforeBegin(func() {
		if _, err := x.e.db.Exec(`UPDATE memberships SET role = 'member' WHERE workspace_id = ? AND user_id = ?`, x.ws, x.owner.id); err != nil {
			t.Error(err)
		}
	})
	got, err := x.e.s.listDataSourceApprovals(context.Background(), x.ws, x.owner.id, "")
	var coded *apierr.Error
	if !errors.As(err, &coded) || coded.Status != http.StatusForbidden || len(got.Approvals) != 0 {
		t.Fatalf("the queue for an admin demoted before its snapshot = %+v, %v, want 403 and nothing", got, err)
	}
}

func TestDraftStatusAsksTheSpaceAndAppAccessInItsSnapshot(t *testing.T) {
	x := newSourceWorld(t)
	x.mustRequest(x.alice, x.shared, x.app)
	x.e.dbHooks.BeforeBegin(func() {
		if _, err := x.e.db.Exec(`DELETE FROM space_members WHERE space_id = ? AND user_id = ?`, x.shared.ID, x.alice.id); err != nil {
			t.Error(err)
		}
	})
	got, err := x.e.s.dataSourceStatus(context.Background(), x.shared, Actor{UserID: x.alice.id}, x.app.ID)
	if !errors.Is(err, ErrNotFound) || len(got.Slots) != 0 {
		t.Fatalf("the status for an editor removed before its snapshot = %+v, %v, want ErrNotFound and nothing", got, err)
	}
}

func TestADecisionAsksTheAdminRoleInItsTransaction(t *testing.T) {
	x := newSourceWorld(t)
	req := x.mustRequest(x.alice, x.shared, x.app)
	before := x.count(`SELECT count(*) FROM audit_events WHERE action = 'app_data_source_approved'`)
	x.e.dbHooks.BeforeBegin(func() {
		if _, err := x.e.db.Exec(`UPDATE memberships SET role = 'member' WHERE workspace_id = ? AND user_id = ?`, x.ws, x.owner.id); err != nil {
			t.Error(err)
		}
	})
	_, err := x.e.s.decideDataSource(context.Background(), x.ws, x.owner.id, req.ID, "approve")
	var coded *apierr.Error
	if !errors.As(err, &coded) || coded.Status != http.StatusForbidden {
		t.Fatalf("a decision by an admin demoted before its transaction = %v, want 403", err)
	}
	if got := x.count(`SELECT count(*) FROM app_data_source_approvals WHERE id = ? AND status = 'requested'`, req.ID); got != 1 {
		t.Fatal("the refused decision changed the request")
	}
	if got := x.count(`SELECT count(*) FROM audit_events WHERE action = 'app_data_source_approved'`); got != before {
		t.Fatal("the refused decision was audited")
	}
}

func TestARecordActionKeepsTheSourceValuesOfASingleScreenApp(t *testing.T) {
	x := newSourceWorld(t)
	x.approved(x.app)
	expect(t, x.publishTry(x.alice, x.shared, x.app), http.StatusOK)
	if x.app.liveDef != nil && x.app.draftDef.hasScreens() {
		t.Fatal("the fixture is meant to be a single-screen app")
	}
	rec := x.alice.do(http.MethodPost, appPath(x.shared, x.app.ID, "/actions"), action(x.app, "add_expense", map[string]any{"description": "Lunch", "amount": "12.25"}))
	expect(t, rec, http.StatusOK)
	slot := usage(t, sourcesOf(t, decode[[]map[string]any](t, rec)))
	if slot["used_bytes"] != float64(x.alice.id*megabyte) {
		t.Fatalf("the action's reply cleared the values: %v", slot)
	}
}

func TestASlotNameIsOneTheRendererCanBind(t *testing.T) {
	for _, want := range []string{"constructor", "prototype", "__proto__"} {
		if !slices.Contains(unbindableNames, want) {
			t.Errorf("%q is not in the list of names a path can't carry", want)
		}
	}
	for _, name := range unbindableNames {
		d := sourceDefinition(t, "used_bytes")
		d.DataSources = map[string]DataSourceSlot{name: {Kind: "storage_usage", Read: []string{"used_bytes"}}}
		if _, err := d.Check(); err == nil {
			t.Errorf("a slot called %q was accepted", name)
		}
	}
	d := sourceDefinition(t, "used_bytes")
	d.DataSources = map[string]DataSourceSlot{"usage": {Kind: "storage_usage", Read: []string{"used_bytes"}}, "construct": {Kind: "storage_usage", Read: []string{"used_bytes"}}}
	if _, err := d.Check(); err != nil {
		t.Fatalf("names that only look like them were refused: %v", err)
	}
}
