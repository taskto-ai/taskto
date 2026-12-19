package dictation

import (
	"context"
	"log/slog"
	"time"

	"taskto.ai/taskto/internal/usage"
)

func (s *Service) recordUsage(ctx context.Context, userID, workspaceID int64, api apiEngine, used Tokens) {
	entry := usage.Entry{
		User: userID, Workspace: workspaceID, Source: usage.SourceDictation, Engine: EngineAPI, Model: api.model,
		Turns: 1, At: time.Now(),
	}
	if api.key != "" {
		entry.Funding = usage.FundingWorkspaceKey
	}
	if used.Input != nil {
		entry.Input = *used.Input
	} else {
		entry.InputUnreported = true
	}
	if used.Output != nil {
		entry.Output = *used.Output
	} else {
		entry.OutputUnreported = true
	}
	if err := usage.Record(context.WithoutCancel(ctx), s.db, entry); err != nil {
		slog.Warn("dictation: recording usage failed", "workspace", workspaceID, "err", err)
	}
}
