package agenttools

import (
	"context"
	"log/slog"
)

func (s *Service) countCall(ctx context.Context, c Caller, name string) {
	if s.activity == nil || c.User < 1 || c.Workspace < 1 {
		return
	}
	if err := s.activity.ToolCall(context.WithoutCancel(ctx), c.Workspace, c.User, name); err != nil {
		slog.WarnContext(ctx, "agent tools: counting a call failed", "tool", name, "err", err)
	}
}
