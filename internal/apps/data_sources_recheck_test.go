package apps

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/apierr"
)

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
