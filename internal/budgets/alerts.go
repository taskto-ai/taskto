package budgets

import (
	"context"
	"database/sql"
	"log/slog"
	"math/big"
	"strconv"
	"time"

	"taskto.ai/taskto/internal/notifications"
)

var thresholds = []int64{80, 100}

const alertRetention = 400 * 24 * time.Hour

func (s *Service) alert(ctx context.Context, workspace, user int64) {
	if err := s.alertTx(context.WithoutCancel(ctx), workspace, user); err != nil {
		slog.Warn("budgets: checking the alert thresholds", "err", err)
	}
}

func (s *Service) alertTx(ctx context.Context, workspace, user int64) error {
	now := s.now().UTC()
	month := now.Format("2006-01")
	due, err := s.dueAlerts(ctx, workspace, user, now, month)
	if err != nil || len(due) == 0 {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	for _, percent := range due {
		res, err := tx.ExecContext(ctx, `INSERT INTO usage_budget_alerts (workspace_id, user_id, month, threshold) VALUES (?, ?, ?, ?)
			ON CONFLICT DO NOTHING`, workspace, user, month, percent)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			if err != nil {
				return err
			}
			continue
		}
		if err := notify(ctx, tx, workspace, user, percent, month); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM usage_budget_alerts WHERE workspace_id = ? AND month < ?`, workspace, now.Add(-alertRetention).Format("2006-01")); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) dueAlerts(ctx context.Context, workspace, user int64, now time.Time, month string) ([]int64, error) {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	sent := map[int64]bool{}
	rows, err := tx.QueryContext(ctx, `SELECT threshold FROM usage_budget_alerts WHERE workspace_id = ? AND user_id = ? AND month = ?`, workspace, user, month)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var percent int64
		if err := rows.Scan(&percent); err != nil {
			_ = rows.Close()
			return nil, err
		}
		sent[percent] = true
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(sent) >= len(thresholds) {
		return nil, nil
	}
	eff, err := effectiveCapOf(ctx, tx, workspace, user)
	if err != nil || !eff.capped || eff.micro == 0 {
		return nil, err
	}
	spend, err := s.prices.WorkspacePaidMonth(ctx, tx, workspace, user, now)
	if err != nil {
		return nil, err
	}
	limit := capScaled(eff.micro)
	var due []int64
	for _, percent := range thresholds {
		if !sent[percent] && new(big.Int).Mul(spend.Cost, big.NewInt(100)).Cmp(new(big.Int).Mul(limit, big.NewInt(percent))) >= 0 {
			due = append(due, percent)
		}
	}
	return due, nil
}

func notify(ctx context.Context, tx *sql.Tx, workspace, user, percent int64, month string) error {
	key := "budget:" + month + ":" + strconv.FormatInt(percent, 10)
	if err := notifications.Add(ctx, tx, notifications.Notice{
		UserID: user, WorkspaceID: workspace, Kind: notifications.KindBudgetReached, Ref: notifications.Ref{Percent: percent}, DedupeKey: key,
	}); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT user_id FROM memberships WHERE workspace_id = ? AND role = 'admin' AND user_id <> ?`, workspace, user)
	if err != nil {
		return err
	}
	var admins []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			_ = rows.Close()
			return err
		}
		admins = append(admins, id)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, admin := range admins {
		if err := notifications.Add(ctx, tx, notifications.Notice{
			UserID: admin, WorkspaceID: workspace, Kind: notifications.KindBudgetMemberReached,
			Ref: notifications.Ref{Percent: percent, User: user}, DedupeKey: key + ":" + strconv.FormatInt(user, 10),
		}); err != nil {
			return err
		}
	}
	return nil
}
