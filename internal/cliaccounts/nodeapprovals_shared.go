package cliaccounts

import (
	"context"
	"encoding/json"

	"taskto.ai/taskto/internal/toolapproval"
)

const (
	approvalLife        = toolapproval.Life
	maxPendingPerTurn   = toolapproval.MaxPendingPerChat
	maxQuestionsPerTurn = toolapproval.MaxRowsPerChat
	summaryBudget       = toolapproval.SummaryBudget
	maxShownKeys        = toolapproval.MaxShownKeys
)

var (
	maxPendingPerUser = toolapproval.MaxPendingPerUser
	exactlyOne        = toolapproval.ExactlyOne
)

func approvalHash(name string, args json.RawMessage) string {
	return toolapproval.Hash(name, args)
}

func argumentObject(args json.RawMessage) (map[string]json.RawMessage, bool) {
	return toolapproval.ArgumentObject(args)
}

func approvalTargets(ctx context.Context, q toolapproval.Querier, args json.RawMessage) (string, error) {
	return toolapproval.Targets(ctx, q, args)
}

func approvalSummary(object map[string]json.RawMessage, hash string) (string, bool) {
	return toolapproval.Summary(object, hash)
}
