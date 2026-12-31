package cliaccounts

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/conversations"
)

var errNodeGone = errors.New("this computer is no longer paired with your account, or no longer runs your conversations")

var errNodeRow = errors.New("the record of a turn on your computer could not be read: try again")

var errTurnStopped = errors.New("the turn was stopped before it reached your computer")

var errNodeRefused = errors.New("your computer can't run this turn now")

const maxDoneText = 2048

type nodeRow struct {
	execution                     string
	turnID                        string
	attempt                       int
	nodeBoot                      string
	node                          int64
	user                          int64
	workspace                     int64
	conversation                  int64
	account                       int64
	generation                    int64
	cli                           cliworker.CLI
	slot                          int
	startedAt                     int64
	deadlineAt                    int64
	endedAt                       sql.NullInt64
	endKind                       sql.NullString
	doneStatus                    sql.NullString
	doneText                      sql.NullString
	startUnknown, approvalExpired bool
	nonce                         string
	model                         string
}

const nodeRowColumns = `execution, turn_id, attempt, node_boot, node_id, user_id, workspace_id, conversation_id, account_id, generation, cli, slot,
	started_at, deadline_at, ended_at, end_kind, done_status, done_text, tools_nonce, model, start_unknown, approval_expired`

func scanNodeRow(sc interface{ Scan(...any) error }) (nodeRow, error) {
	var r nodeRow
	var cli string
	err := sc.Scan(&r.execution, &r.turnID, &r.attempt, &r.nodeBoot, &r.node, &r.user, &r.workspace, &r.conversation, &r.account, &r.generation, &cli, &r.slot,
		&r.startedAt, &r.deadlineAt, &r.endedAt, &r.endKind, &r.doneStatus, &r.doneText, &r.nonce, &r.model, &r.startUnknown, &r.approvalExpired)
	r.cli = cliworker.CLI(cli)
	return r, err
}

func (r nodeRow) ended() bool { return r.endedAt.Valid }

func (r nodeRow) lost() bool { return r.endKind.String == "lost" }

func (r nodeRow) replaceable() bool { return r.attempt == 1 && r.lost() && r.nodeBoot != "" }

func (r nodeRow) wire() string {
	if r.attempt <= 1 {
		return r.execution
	}
	return fmt.Sprintf("r%d-%s", r.attempt, r.turnID)
}

const seqStride = cliworker.NodeMaxTurnEvents + 2

func (r nodeRow) seqBase() int { return (r.attempt - 1) * seqStride }

func executionOf(turn string, attempt int) string {
	if attempt == 1 {
		return turn
	}
	return fmt.Sprintf("%s~r%d", turn, attempt)
}

func fallbackFor(r nodeRow) string {
	if r.cli == cliworker.Codex || r.cli == cliworker.OpenCode {
		return ""
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("fallback-session\x00%s\x00%d", r.execution, r.startedAt)))
	b := sum[:16]
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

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

func nextAttempt(c choice) int {
	if c.replaces != nil {
		return c.replaces.attempt + 1
	}
	return 1
}

func (s *Service) insertNodeTurn(ctx context.Context, p conversations.Principal, c choice, id, boot, model string) (nodeRow, error) {
	now := s.clock().UnixMilli()
	attempt, deadline := 1, now+cliworker.DefaultTurnTimeout.Milliseconds()
	if r := c.replaces; r != nil {
		if !r.replaceable() {
			return nodeRow{}, errNodeRefused
		}
		attempt, deadline = r.attempt+1, r.deadlineAt
	}
	if _, err := s.db.ExecContext(ctx, `UPDATE node_turns SET ended_at = max(started_at, ?), end_kind = 'expired', done_status = 'failed', done_text = ?
		WHERE node_id = ? AND ended_at IS NULL AND deadline_at <= ?`, now, endText("expired"), c.row.node, now); err != nil {
		return nodeRow{}, err
	}
	row, err := scanNodeRow(s.db.QueryRowContext(ctx, `INSERT INTO node_turns (execution, turn_id, attempt, node_boot, node_id, user_id, workspace_id, conversation_id, account_id, generation,
		cli, slot, started_at, deadline_at, tools_nonce, model) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING `+nodeRowColumns,
		executionOf(id, attempt), id, attempt, boot, c.row.node, p.User, p.Workspace, p.Conversation, c.row.id, c.row.generation, string(c.cli()), c.row.ref.number(),
		now, deadline, newBoot(), model))
	if err != nil {
		slog.WarnContext(ctx, "cli turn: the computer's turn was not recorded", "turn", id, "err", err)
		return nodeRow{}, errNodeRefused
	}
	return row, nil
}

type nodeEnd struct {
	kind            string
	status          cliworker.Status
	text            string
	unknown         bool
	approvalExpired bool
}

func cutText(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return strings.ToValidUTF8(text[:limit], "")
}

func (s *Service) endNodeTurn(ctx context.Context, execution string, e nodeEnd) (bool, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE node_turns SET ended_at = max(started_at, ?), end_kind = ?, done_status = ?, done_text = ?,
		approval_expired = ?, start_unknown = CASE WHEN ? THEN 1 ELSE start_unknown END
		WHERE execution = ? AND ended_at IS NULL`,
		s.clock().UnixMilli(), e.kind, string(e.status), cutText(e.text, maxDoneText), e.approvalExpired, e.unknown, execution)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func (s *Service) nodeOnline(node int64) bool { return s.nodes != nil && s.nodes.Online(node) }

func (s *Service) nodeAsksAlways(node int64) bool { return s.nodes == nil || s.nodes.AsksAlways(node) }

const placeableNode = ` AND EXISTS (SELECT 1 FROM node_workspaces w WHERE w.node_id = n.id AND w.workspace_id = ?)`

func (s *Service) placeable(ctx context.Context, user, workspace, node int64) bool {
	if s.nodes == nil {
		return false
	}
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 `+liveNodeFrom+placeableNode, node, user, workspace).Scan(&one)
	return err == nil
}

const (
	dispatchJoins = `FROM node_turn_live t
	JOIN memberships m ON m.workspace_id = t.workspace_id AND m.user_id = t.user_id
	JOIN workspaces w ON w.id = t.workspace_id AND w.nodes = 'allowed'
	JOIN cli_accounts a ON a.id = t.account_id AND a.generation = t.generation AND a.node_id = t.node_id
	JOIN conversations c ON c.id = t.conversation_id`
	dispatchWhere = `t.execution = ? AND t.deadline_at > ?`
	dispatchFrom  = dispatchJoins + ` WHERE ` + dispatchWhere
)

func (s *Service) dispatchReadable(ctx context.Context, execution string) (bool, error) {
	var one int
	err := s.db.QueryRowContext(ctx, `SELECT 1 `+dispatchFrom, execution, s.clock().UnixMilli()).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (s *Service) dispatchable(ctx context.Context, row nodeRow) (bool, error) {
	ok, err := s.dispatchReadable(ctx, row.execution)
	if ok || err != nil {
		return ok, err
	}
	end := nodeEnd{kind: "revoked", status: cliworker.StatusFailed, text: endText("revoked")}
	if s.clock().UnixMilli() >= row.deadlineAt {
		end = nodeEnd{kind: "expired", status: cliworker.StatusFailed, text: endText("expired")}
	}
	if _, err := s.endNodeTurn(context.WithoutCancel(ctx), row.execution, end); err != nil {
		slog.WarnContext(ctx, "cli turn: a turn that lost its access was not ended", "turn", row.execution, "err", err)
	}
	return false, nil
}
