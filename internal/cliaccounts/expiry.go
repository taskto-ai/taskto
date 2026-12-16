package cliaccounts

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"taskto.ai/taskto/internal/clifiles"
	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
)

type expiryJob struct {
	id, conversation, user, workspace, node, generation int64
	identity                                            string
	target                                              cliworker.Expiry
}

type expiryWorker interface {
	Expire(context.Context, cliowner.Account, int64, cliworker.Expiry) error
}

func (s *Service) SweepExpired(ctx context.Context, now time.Time) error {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	retry := now.Add(time.Hour).UnixMilli()
	var failure error
	for range 32 {
		var j expiryJob
		err := s.db.QueryRowContext(ctx, `UPDATE cli_expiry SET retry_at = ? WHERE id = (
			SELECT id FROM cli_expiry WHERE retry_at <= ? ORDER BY retry_at, id LIMIT 1)
			RETURNING id, conversation_id, user_id, identity, workspace_id, coalesce(node_id,0),
			coalesce(generation,0), copy_key, session_id`, retry, now.UnixMilli()).Scan(
			&j.id, &j.conversation, &j.user, &j.identity, &j.workspace, &j.node, &j.generation, &j.target.CopyKey, &j.target.Session)
		if errors.Is(err, sql.ErrNoRows) {
			break
		}
		if err != nil {
			return err
		}
		if err := s.expireOne(ctx, j); err != nil {
			failure = errors.New("CLI cleanup pending")
			continue
		}
		if _, err := s.db.ExecContext(ctx, `DELETE FROM cli_expiry WHERE id = ? AND retry_at = ?`, j.id, retry); err != nil {
			return err
		}
	}
	return failure
}

func (s *Service) expireOne(parent context.Context, j expiryJob) error {
	ctx, cancel := context.WithTimeout(parent, 30*time.Second)
	defer cancel()
	if err := s.expiryAllowed(ctx, j); err != nil {
		return err
	}
	if j.generation != 0 {
		var slot int
		var shared int64
		err := s.db.QueryRowContext(ctx, `SELECT cli, coalesce(slot,0), coalesce(shared_account_id,0)
			FROM cli_accounts WHERE generation = ? AND user_id = ? AND node_id IS nullif(?,0)
			AND NOT EXISTS (SELECT 1 FROM cli_transcripts WHERE generation = ? AND session_id = ?)`,
			j.generation, j.user, j.node, j.generation, j.target.Session).Scan(&j.target.CLI, &slot, &shared)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		j.target.Slot = refOf(j.target.CLI, slot).slot
		if shared != 0 {
			j.target.Slot = sharedSlot(shared)
		}
	}
	if !j.target.Valid() {
		return nil
	}
	var worker expiryWorker
	var a cliowner.Account
	if j.node != 0 {
		node, owner, err := s.NodeFiles().Node(ctx, j.user, j.workspace, j.node)
		if errors.Is(err, clifiles.ErrNodeGone) {
			return nil
		}
		if err != nil {
			return err
		}
		worker, _ = node.(expiryWorker)
		a = owner
	} else {
		if err := s.Usable(ctx); err != nil {
			return err
		}
		var err error
		if a, err = s.Account(ctx, j.user); err != nil {
			return err
		}
		worker, _ = s.FilesWorker().(expiryWorker)
	}
	if worker == nil || a.Identity != j.identity || a.User != j.user {
		return ErrNotReady
	}
	if err := s.expiryAllowed(ctx, j); err != nil {
		return err
	}
	return worker.Expire(ctx, a, j.conversation, j.target)
}

func (s *Service) expiryAllowed(ctx context.Context, j expiryJob) error {
	var active bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (
			SELECT 1 FROM users u JOIN memberships m ON m.user_id = u.id
			WHERE u.id = ? AND u.cli_identity = ? AND u.disabled_at IS NULL AND m.workspace_id = ?
			AND NOT EXISTS (SELECT 1 FROM account_deletions WHERE user_id = u.id)
			AND NOT EXISTS (SELECT 1 FROM conversations WHERE id = ?))`, j.user, j.identity, j.workspace, j.conversation).Scan(&active)
	if err != nil {
		return err
	}
	if !active {
		return ErrNotReady
	}
	if j.node != 0 && !s.placeable(ctx, j.user, j.workspace, j.node) {
		return ErrNotReady
	}
	return nil
}
