package cliaccounts

import (
	"context"
	"database/sql"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/unattended"
)

type spaceCopy struct {
	space   int64
	current bool
	shared  bool
}

func copiesOf(ctx context.Context, tx *sql.Tx, conversation int64) ([]spaceCopy, error) {
	rows, err := tx.QueryContext(ctx, `SELECT f.space_id, s.id IS NOT NULL AND NOT EXISTS (SELECT 1 FROM space_deletions d
			WHERE d.space_id = s.id AND d.space_generation = s.generation AND d.state IN ('requested', 'purging')), coalesce(s.kind = 'shared', 0)
		FROM cli_file_copies f LEFT JOIN spaces s ON s.id = f.space_id AND s.generation = f.generation
		WHERE f.conversation_id = ?`, conversation)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []spaceCopy
	for rows.Next() {
		var c spaceCopy
		if err := rows.Scan(&c.space, &c.current, &c.shared); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Service) copiesAllowed(ctx context.Context, tx *sql.Tx, r unattended.Row) error {
	copies, err := copiesOf(ctx, tx, r.Conversation)
	if err != nil {
		return err
	}
	lost := unattended.Refuse(unattended.ReasonSpaceLost, "a space whose files this turn has is no longer open to it")
	policy := agentpolicy.On(s.policy, tx)
	for _, c := range copies {
		if !c.current {
			return lost
		}
		if readable, err := access.CanReadIn(ctx, tx, r.User, c.space); err != nil {
			return err
		} else if !readable {
			return lost
		}
		if !c.shared {
			continue
		}
		d, err := policy.Admit(ctx, agentpolicy.Request{Workspace: r.Workspace, Kind: agentpolicy.KindSpaceAccess, Space: c.space})
		if err != nil {
			return err
		}
		if !d.Allowed {
			return unattended.Refuse(unattended.ReasonSpaceLost, "this workspace's agent policy closed a space whose files this turn has")
		}
	}
	return nil
}

func (s *Service) RoutineSpaces(ctx context.Context, tx *sql.Tx, workspace, owner, conversation int64) error {
	return s.copiesAllowed(ctx, tx, unattended.Row{Work: unattended.Work{Workspace: workspace, User: owner, Conversation: conversation}})
}
