package speech

import (
	"context"
	"log/slog"
	"time"

	"taskto.ai/taskto/internal/usage"
)

func (s *Service) recordUsage(ctx context.Context, userID, workspaceID int64, api apiEngine) {
	entry := usage.Entry{
		User: userID, Workspace: workspaceID, Source: usage.SourceSpeech, Engine: EngineAPI, Model: api.model,
		InputUnreported: true, OutputUnreported: true, Turns: 1, At: time.Now(),
	}
	if api.key != "" {
		entry.Funding = usage.FundingWorkspaceKey
	}
	if err := usage.Record(context.WithoutCancel(ctx), s.db, entry); err != nil {
		slog.Warn("speech: recording usage failed", "workspace", workspaceID, "err", err)
	}
}
