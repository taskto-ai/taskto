package nodes

import (
	"context"
	"database/sql"

	"taskto.ai/taskto/internal/auth"
)

func (s *Service) Create(ctx context.Context, user int64) (NodePairing, error) {
	var p NodePairing
	err := s.write(ctx, func(tx *sql.Tx) (err error) {
		p, err = s.createIn(ctx, tx, user)
		return err
	})
	return p, err
}

func (s *Service) Confirm(ctx context.Context, user, id int64, workspaces []int64) error {
	return s.write(ctx, func(tx *sql.Tx) error { return s.confirmIn(ctx, tx, user, id, workspaces) })
}

func (s *Service) SetWorkspaces(ctx context.Context, user, id int64, workspaces []int64) error {
	return s.write(ctx, func(tx *sql.Tx) error { return discardLost(s.setWorkspacesIn(ctx, tx, user, id, workspaces, true)) })
}

func authOptions(s *Service) auth.Options {
	return auth.Options{Key: s.key, HashParams: auth.Params{Memory: 64, Time: 1, Threads: 1}}
}

func discardLost(_ bool, err error) error { return err }
