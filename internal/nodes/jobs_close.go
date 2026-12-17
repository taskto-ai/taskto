package nodes

import (
	"context"
	"time"

	"taskto.ai/taskto/internal/cliowner"
)

const jobStopBeforeClose = 5 * time.Second

func (s *Service) closeAfterStopping(e *Reservation) {
	tokens := s.unfinishedTokens(context.Background(), e.node, e.user)
	if len(tokens) == 0 {
		_ = e.Close()
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), jobStopBeforeClose)
		defer cancel()
		s.stopTokens(ctx, e.user, e.node, tokens)
		_ = e.Close()
	}()
}

func (s *Service) unfinishedTokens(ctx context.Context, node, user int64) []string {
	rows, err := s.db.QueryContext(ctx, `SELECT token FROM node_jobs WHERE node_id = ? AND user_id = ? AND state IN ('starting', 'running') ORDER BY id`, node, user)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var tokens []string
	for rows.Next() {
		var token string
		if rows.Scan(&token) == nil {
			tokens = append(tokens, token)
		}
	}
	return tokens
}

func (s *Service) stopTokens(ctx context.Context, user, node int64, tokens []string) {
	var identity string
	if err := s.db.QueryRowContext(ctx, `SELECT cli_identity FROM users WHERE id = ?`, user).Scan(&identity); err != nil {
		return
	}
	remote, err := s.Remote(user, node)
	if err != nil {
		return
	}
	account := cliowner.Account{User: user, Identity: identity}
	for _, token := range tokens {
		if ctx.Err() != nil {
			return
		}
		_, _ = remote.NodeJobStop(ctx, account, token)
	}
}
