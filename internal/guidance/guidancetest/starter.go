package guidancetest

import (
	"database/sql"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentprofiles"
)

const Sales = "**Before quoting**\n\nUse only facts the user supplies or you verify in accessible documents. Check the quantity, unit price and currency. If the price is missing, ask “What is the unit price and currency?” in the user’s language. Ask only that question and wait for the answer. Ask for any other missing figures before calculating.\n\n**Quote**\n\nShow only the quantity, unit price and subtotal in the supplied currency. Multiply the quantity by the unit price. Leave out all unconfirmed terms, including exclusions. If asked for a full proposal, summarize the customer’s needs, include confirmed terms and suggest a next step.\n\nUse a warm voice."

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
