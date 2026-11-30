package cliaccounts

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/datasource"
	"taskto.ai/taskto/internal/usage"
)

func (s *Service) AIUsageSource() datasource.AIUsageFunc {
	if s == nil {
		return nil
	}
	return s.aiUsage
}

func (s *Service) aiUsage(ctx context.Context, workspace, user int64, from, to time.Time) (datasource.AIUsageData, error) {
	days, err := usage.Daily(ctx, s.db, user, workspace, from, to)
	if err != nil {
		return datasource.AIUsageData{}, err
	}
	limits, err := s.LimitsOf(ctx, workspace, user)
	if err != nil {
		return datasource.AIUsageData{}, err
	}
	out := datasource.AIUsageData{}
	for _, d := range days {
		out.Days = append(out.Days, datasource.AIUsageDay{Day: d.Day, Input: d.InputTokens, Output: d.OutputTokens})
	}
	for _, l := range limits {
		out.Limits = append(out.Limits, datasource.AIUsageLimit{
			Window: l.Window, WindowMinutes: l.WindowMinutes, UsedPercent: l.UsedPercent, ResetsAt: l.ResetsAt, Rejected: l.Status == "rejected",
		})
	}
	return out, nil
}

func (s *Service) LimitsOf(ctx context.Context, workspace, user int64) ([]cliworker.Limit, error) {
	var out []cliworker.Limit
	own, err := s.db.QueryContext(ctx, `SELECT limits FROM cli_accounts
		WHERE user_id = ? AND slot IS NOT NULL AND state = ? AND limits IS NOT NULL ORDER BY id`, user, string(Connected))
	if err != nil {
		return nil, err
	}
	if out, err = appendLimits(out, own); err != nil {
		return nil, err
	}
	if s.shared == nil {
		return out, nil
	}
	mode, err := s.modeOf(ctx, workspace, user)
	if err != nil {
		return nil, err
	}
	if !mode.usesShared() {
		return out, nil
	}
	shared, err := s.db.QueryContext(ctx, `SELECT a.limits FROM cli_shared_accounts a
		JOIN memberships m ON m.workspace_id = a.workspace_id AND m.user_id = ?
		WHERE a.workspace_id = ? AND a.limits IS NOT NULL ORDER BY a.id`, user, workspace)
	if err != nil {
		return nil, err
	}
	return appendLimits(out, shared)
}

func appendLimits(out []cliworker.Limit, rows *sql.Rows) ([]cliworker.Limit, error) {
	defer rows.Close()
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		var limits []cliworker.Limit
		if json.Unmarshal([]byte(raw), &limits) != nil {
			continue
		}
		out = append(out, limits...)
	}
	return out, rows.Err()
}
