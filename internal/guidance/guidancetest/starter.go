package guidancetest

import (
	"database/sql"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentprofiles"
)

const Sales = "**Before quoting**\n\nAsk what the customer needs. Use only prices and terms the person supplies or you can verify in accessible documents. Ask for any missing quantities, prices or terms before calculating a quote.\n\n**Proposal**\n\nSummarize the need, scope and exclusions. Show quantities, unit prices and total with the currency. End with a concrete next step.\n\nUse a warm voice."

func SaveSales(t *testing.T, db *sql.DB, workspace, owner int64) int64 {
	t.Helper()
	store := agentprofiles.New(db, access.New(db, nil))
	p, err := store.Create(t.Context(), agentprofiles.Owner{Scope: agentprofiles.ScopeUser, WorkspaceID: workspace, UserID: owner}, owner, agentprofiles.Changes{
		Name: new("sales-assistant"), Title: new("Sales assistant"), Icon: new("file"),
		Description: new("Draft a proposal based on a customer’s needs and the prices you provide."), Instructions: new(Sales),
	})
	if err != nil {
		t.Fatal(err)
	}
	return p.ID
}
