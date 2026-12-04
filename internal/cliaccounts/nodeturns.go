package cliaccounts

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"unicode/utf8"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/conversations"
)

var errNodeGone = errors.New("this computer is no longer paired with your account, or no longer runs your conversations")

var errNodeRow = errors.New("the record of a turn on your computer could not be read: try again")

var errTurnStopped = errors.New("the turn was stopped before it reached your computer")

var errNodeRefused = errors.New("your computer can't run this turn now")

const maxDoneText = 2048

type nodeRow struct {
	execution    string
	turnID       string
	node         int64
	user         int64
	workspace    int64
	conversation int64
	account      int64
	generation   int64
	cli          cliworker.CLI
	slot         int
	startedAt    int64
	deadlineAt   int64
	endedAt      sql.NullInt64
	endKind      sql.NullString
	doneStatus   sql.NullString
	doneText     sql.NullString
}

const nodeRowColumns = `execution, turn_id, node_id, user_id, workspace_id, conversation_id, account_id, generation, cli, slot,
	started_at, deadline_at, ended_at, end_kind, done_status, done_text`

func scanNodeRow(sc interface{ Scan(...any) error }) (nodeRow, error) {
	var r nodeRow
	var cli string
	err := sc.Scan(&r.execution, &r.turnID, &r.node, &r.user, &r.workspace, &r.conversation, &r.account, &r.generation, &cli, &r.slot,
		&r.startedAt, &r.deadlineAt, &r.endedAt, &r.endKind, &r.doneStatus, &r.doneText)
	r.cli = cliworker.CLI(cli)
	return r, err
}

func (r nodeRow) ended() bool { return r.endedAt.Valid }

func (r nodeRow) pin() pin { return pin{r.account, r.generation} }

func (r nodeRow) ref() ref { return refOf(r.cli, r.slot) }

func (s *Service) nodeRowOf(ctx context.Context, user int64, turn string) (nodeRow, bool, error) {
	r, err := scanNodeRow(s.db.QueryRowContext(ctx, `SELECT `+nodeRowColumns+` FROM node_turns WHERE user_id = ? AND turn_id = ?
		ORDER BY attempt DESC LIMIT 1`, user, turn))
	if errors.Is(err, sql.ErrNoRows) {
		return nodeRow{}, false, nil
	}
	return r, err == nil, err
}

func (s *Service) nodeRowByExecution(ctx context.Context, execution string) (nodeRow, error) {
	return scanNodeRow(s.db.QueryRowContext(ctx, `SELECT `+nodeRowColumns+` FROM node_turns WHERE execution = ?`, execution))
}

func (s *Service) openNodeTurns(ctx context.Context, user, conversation int64) ([]nodeRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+nodeRowColumns+` FROM node_turns
		WHERE user_id = ? AND conversation_id = ? AND ended_at IS NULL ORDER BY started_at`, user, conversation)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []nodeRow
	for rows.Next() {
		r, err := scanNodeRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Service) insertNodeTurn(ctx context.Context, p conversations.Principal, c choice, id string) (nodeRow, error) {
	now := s.clock().UnixMilli()
	_, err := s.db.ExecContext(ctx, `INSERT INTO node_turns (execution, turn_id, node_id, user_id, workspace_id, conversation_id, account_id, generation,
		cli, slot, started_at, deadline_at, tools_nonce) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, id, c.row.node, p.User, p.Workspace, p.Conversation, c.row.id, c.row.generation, string(c.cli()), c.row.ref.number(),
		now, now+cliworker.DefaultTurnTimeout.Milliseconds(), newBoot())
	if err != nil {
		slog.WarnContext(ctx, "cli turn: the computer's turn was not recorded", "turn", id, "err", err)
		return nodeRow{}, errNodeRefused
	}
	return s.nodeRowByExecution(ctx, id)
}

type nodeEnd struct {
	kind    string
	status  cliworker.Status
	text    string
	unknown bool
}

func cutText(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	text = text[:limit]
	for !utf8.ValidString(text) {
		text = text[:len(text)-1]
	}
	return text
}

func (s *Service) endNodeTurn(ctx context.Context, execution string, e nodeEnd) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE node_turns SET ended_at = max(started_at, ?), end_kind = ?, done_status = ?, done_text = ?,
		start_unknown = CASE WHEN ? THEN 1 ELSE start_unknown END
		WHERE execution = ? AND ended_at IS NULL`,
		s.clock().UnixMilli(), e.kind, string(e.status), cutText(e.text, maxDoneText), e.unknown, execution)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *Service) confirmNodeStop(ctx context.Context, execution string) {
	if _, err := s.db.ExecContext(ctx, `UPDATE node_turns SET stop_confirmed_at = ? WHERE execution = ? AND ended_at IS NOT NULL AND stop_confirmed_at IS NULL`,
		s.clock().UnixMilli(), execution); err != nil {
		slog.WarnContext(ctx, "cli turn: noting that a computer stopped a turn", "turn", execution, "err", err)
	}
}

func (s *Service) nodeOnline(node int64) bool { return s.nodes != nil && s.nodes.Online(node) }

const placeableNode = ` AND EXISTS (SELECT 1 FROM node_workspaces w WHERE w.node_id = n.id AND w.workspace_id = ?)`

func (s *Service) placeable(ctx context.Context, user, workspace, node int64) bool {
	if s.nodes == nil {
		return false
	}
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 `+liveNodeFrom+placeableNode, node, user, workspace).Scan(&one)
	return err == nil
}
