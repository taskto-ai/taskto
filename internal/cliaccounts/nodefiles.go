package cliaccounts

import (
	"context"
	"database/sql"
	"errors"

	"taskto.ai/taskto/internal/clifiles"
	"taskto.ai/taskto/internal/cliowner"
)

type nodeFiles struct{ s *Service }

func (s *Service) NodeFiles() clifiles.Nodes { return nodeFiles{s} }

func (n nodeFiles) Node(ctx context.Context, user, workspace, node int64) (clifiles.Worker, cliowner.Account, error) {
	var one int
	err := n.s.db.QueryRowContext(ctx, `SELECT 1 FROM nodes WHERE id = ? AND user_id = ? AND confirmed_at IS NOT NULL AND removed_at IS NULL`, node, user).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, cliowner.Account{}, clifiles.ErrNodeGone
	}
	if err != nil {
		return nil, cliowner.Account{}, err
	}
	if !n.s.placeable(ctx, user, workspace, node) {
		return nil, cliowner.Account{}, clifiles.ErrNodeOffline
	}
	remote, acct, err := nodeLogins{s: n.s, node: node}.remote(ctx, user)
	if errors.Is(err, ErrNodeOffline) || errors.Is(err, errNoNode) {
		return nil, cliowner.Account{}, clifiles.ErrNodeOffline
	}
	if err != nil {
		return nil, cliowner.Account{}, err
	}
	return remote, acct, nil
}
