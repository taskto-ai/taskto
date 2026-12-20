package usageinvoices

import (
	"context"
	"testing"

	"taskto.ai/taskto/internal/apitypes/nonnull"
)

func TestInvoiceReportListsAreNeverNil(t *testing.T) {
	w := newWorld(t)
	empty, err := w.svc.Report(context.Background(), w.ws, "", "")
	if err != nil {
		t.Fatal(err)
	}
	nonnull.Require(t, empty)
	w.spent(w.ws, &w.bob, "2026-12-05", "claude", "sonnet", "workspace_key", 1)
	filled, err := w.svc.Report(context.Background(), w.ws, "", "")
	if err != nil {
		t.Fatal(err)
	}
	nonnull.Require(t, filled)
}
