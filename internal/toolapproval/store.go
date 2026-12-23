package toolapproval

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"taskto.ai/taskto/internal/audit"
)

var (
	ErrNotFound = errors.New("no such question for this person")
	ErrNotValid = errors.New("no live approval for this call")
	ErrBusy     = errors.New("too many questions are waiting for the owner")
	ErrShape    = errors.New("the arguments are not one object the owner can be shown")
	ErrInactive = errors.New("the conversation can not use tools for its owner now")
	ErrClass    = errors.New("only a class an admin can make mandatory is asked about")
	ErrRefused  = errors.New("the owner said no to this call a moment ago")
)

type RefusedError struct {
	Until time.Time
	First bool
}

func (e *RefusedError) Error() string { return ErrRefused.Error() }

func (e *RefusedError) Is(target error) bool { return target == ErrRefused }

var approvableClasses = []string{"write", "destructive", "external", "browser", "computer"}

func Classes() []string { return slices.Clone(approvableClasses) }

type State string

const (
	Pending State = "pending"
	Allowed State = "allowed"
	Denied  State = "denied"
	Used    State = "used"
	Expired State = "expired"
)

type Call struct {
	Workspace    int64
	User         int64
	Conversation int64
	Tool         string
	Class        string
	Args         json.RawMessage
}

type Question struct {
	ID      string
	State   State
	Summary string
	New     bool
}

type Store struct {
	db    *sql.DB
	clock func() time.Time
}

func NewStore(db *sql.DB, clock func() time.Time) *Store {
	if clock == nil {
		clock = time.Now
	}
	return &Store{db: db, clock: clock}
}

func newID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return idPrefix + hex.EncodeToString(b[:]), nil
}

const ComputerPrefix = "na_"

func IsComputerID(id string) bool { return strings.HasPrefix(id, ComputerPrefix) }

func IsID(id string) bool {
	return len(id) == len(idPrefix)+32 && id[:len(idPrefix)] == idPrefix
}

const (
	retireExpiredQuery = `UPDATE agent_tool_approvals SET state = 'expired'
		WHERE conversation_id = ? AND state IN ('pending', 'allowed') AND expires_at <= ?`
	retireReturningQuery = retireExpiredQuery + ` RETURNING class`
	heldQuery            = `SELECT id, answered_at FROM agent_tool_approvals
		WHERE conversation_id = ? AND user_id = ? AND workspace_id = ? AND args_hash = ? AND targets = ?
			AND state = 'denied' AND answered_at > ?
		ORDER BY answered_at DESC LIMIT 1`
	markHeldQuery = `UPDATE agent_tool_approvals SET held_at = ? WHERE id = ? AND state = 'denied' AND held_at IS NULL`
	pruneQuery    = `DELETE FROM agent_tool_approvals WHERE user_id = ? AND expires_at < ?`
	liveQuery     = `SELECT id, state, summary FROM agent_tool_approvals
		WHERE conversation_id = ? AND user_id = ? AND workspace_id = ? AND args_hash = ? AND targets = ?
			AND state IN ('pending', 'allowed') AND expires_at > ?`
	askQuery = `INSERT INTO agent_tool_approvals
		(id, workspace_id, user_id, conversation_id, tool, class, args_hash, targets, summary, state, created_at, expires_at)
		SELECT ?, c.workspace_id, c.owner_id, c.id, ?, ?, ?, ?, ?, 'pending', ?, ?
		FROM conversations c
		WHERE c.id = ? AND c.workspace_id = ? AND c.owner_id = ?
			AND c.trashed_at IS NULL AND c.archived_at IS NULL AND c.tools_held = 0
			AND NOT EXISTS (SELECT 1 FROM conversation_members cm WHERE cm.conversation_id = c.id AND cm.role = 'participant')
			AND EXISTS (SELECT 1 FROM memberships m JOIN users u ON u.id = m.user_id
				WHERE m.workspace_id = c.workspace_id AND m.user_id = c.owner_id AND u.disabled_at IS NULL)
			AND (SELECT count(*) FROM agent_tool_approvals WHERE conversation_id = c.id AND state = 'pending' AND expires_at > ?) < ?
			AND (SELECT count(*) FROM agent_tool_approvals WHERE user_id = c.owner_id AND state = 'pending' AND expires_at > ?) < ?
			AND (SELECT count(*) FROM agent_tool_approvals WHERE conversation_id = c.id) < ?`
	activeQuery = `SELECT EXISTS (SELECT 1 FROM conversations c
		WHERE c.id = ? AND c.workspace_id = ? AND c.owner_id = ?
			AND c.trashed_at IS NULL AND c.archived_at IS NULL AND c.tools_held = 0
			AND NOT EXISTS (SELECT 1 FROM conversation_members cm WHERE cm.conversation_id = c.id AND cm.role = 'participant')
			AND EXISTS (SELECT 1 FROM memberships m JOIN users u ON u.id = m.user_id
				WHERE m.workspace_id = c.workspace_id AND m.user_id = c.owner_id AND u.disabled_at IS NULL))`
	answerQuery = `UPDATE agent_tool_approvals SET state = ?, answered_at = ?
		WHERE id = ? AND workspace_id = ? AND user_id = ? AND conversation_id = ? AND state = 'pending' AND expires_at > ?
		RETURNING tool, class`
	holdsQuery = `SELECT 1 FROM agent_tool_approvals a
		WHERE a.id = ? AND a.state = 'used' AND a.workspace_id = ? AND a.user_id = ? AND a.conversation_id = ?
			AND a.tool = ? AND a.args_hash = ? AND (? = 0 OR a.targets = ?)
			AND EXISTS (SELECT 1 FROM conversations c
				WHERE c.id = a.conversation_id AND c.workspace_id = a.workspace_id AND c.owner_id = a.user_id
					AND c.trashed_at IS NULL AND c.archived_at IS NULL AND c.tools_held = 0
					AND NOT EXISTS (SELECT 1 FROM conversation_members cm WHERE cm.conversation_id = c.id AND cm.role = 'participant')
					AND EXISTS (SELECT 1 FROM memberships m JOIN users u ON u.id = m.user_id
						WHERE m.workspace_id = c.workspace_id AND m.user_id = c.owner_id AND u.disabled_at IS NULL))`
	claimQuery = `UPDATE agent_tool_approvals SET state = 'used'
		WHERE state = 'allowed' AND workspace_id = ? AND user_id = ? AND conversation_id = ? AND tool = ?
			AND args_hash = ? AND targets = ? AND expires_at > ?
			AND EXISTS (SELECT 1 FROM conversations c
				WHERE c.id = agent_tool_approvals.conversation_id AND c.workspace_id = agent_tool_approvals.workspace_id
					AND c.owner_id = agent_tool_approvals.user_id
					AND c.trashed_at IS NULL AND c.archived_at IS NULL AND c.tools_held = 0
					AND NOT EXISTS (SELECT 1 FROM conversation_members cm WHERE cm.conversation_id = c.id AND cm.role = 'participant')
					AND EXISTS (SELECT 1 FROM memberships m JOIN users u ON u.id = m.user_id
						WHERE m.workspace_id = c.workspace_id AND m.user_id = c.owner_id AND u.disabled_at IS NULL))
		RETURNING id`
)

func (s *Store) Ask(ctx context.Context, c Call) (Question, error) {
	if !slices.Contains(approvableClasses, c.Class) {
		return Question{}, ErrClass
	}
	hash, err := CallHash(c.Tool, c.Args)
	if err != nil {
		return Question{}, ErrShape
	}
	object, shaped := ArgumentObject(c.Args)
	if !shaped {
		return Question{}, ErrShape
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Question{}, err
	}
	defer func() { _ = tx.Rollback() }()
	now := s.clock().UnixMilli()
	if _, err := tx.ExecContext(ctx, retireExpiredQuery, c.Conversation, now); err != nil {
		return Question{}, err
	}
	if _, err := tx.ExecContext(ctx, pruneQuery, c.User, now-keepMilliseconds); err != nil {
		return Question{}, err
	}
	targets, err := Targets(ctx, tx, c.Args)
	if err != nil {
		return Question{}, err
	}
	var heldID string
	var answered int64
	err = tx.QueryRowContext(ctx, heldQuery, c.Conversation, c.User, c.Workspace, hash, targets, now-denyHoldMilliseconds).Scan(&heldID, &answered)
	if err == nil {
		res, err := tx.ExecContext(ctx, markHeldQuery, now, heldID)
		if err != nil {
			return Question{}, err
		}
		first, err := res.RowsAffected()
		if err != nil {
			return Question{}, err
		}
		if err := tx.Commit(); err != nil {
			return Question{}, err
		}
		return Question{}, &RefusedError{Until: time.UnixMilli(answered + denyHoldMilliseconds).UTC(), First: first == 1}
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Question{}, err
	}
	var q Question
	err = tx.QueryRowContext(ctx, liveQuery, c.Conversation, c.User, c.Workspace, hash, targets, now).Scan(&q.ID, &q.State, &q.Summary)
	if err == nil {
		return q, tx.Commit()
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Question{}, err
	}
	summary, shown := Summary(object, hash)
	if !shown {
		return Question{}, ErrShape
	}
	id, err := newID()
	if err != nil {
		return Question{}, err
	}
	res, err := tx.ExecContext(ctx, askQuery, id, c.Tool, c.Class, hash, targets, summary, now, now+maxLifeMilliseconds,
		c.Conversation, c.Workspace, c.User, now, MaxPendingPerChat, now, MaxPendingPerUser, MaxRowsPerChat)
	if err == nil {
		n, rowsErr := res.RowsAffected()
		if rowsErr != nil {
			return Question{}, rowsErr
		}
		if n == 1 {
			return Question{ID: id, State: Pending, Summary: summary, New: true}, tx.Commit()
		}
		var active bool
		if err := tx.QueryRowContext(ctx, activeQuery, c.Conversation, c.Workspace, c.User).Scan(&active); err != nil {
			return Question{}, err
		}
		if !active {
			return Question{}, ErrInactive
		}
		return Question{}, ErrBusy
	}
	return Question{}, err
}

func (s *Store) Answer(ctx context.Context, workspace, user, conversation int64, id string, allow bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	state := Denied
	if allow {
		state = Allowed
	}
	now := s.clock().UnixMilli()
	var tool, class string
	err = tx.QueryRowContext(ctx, answerQuery, string(state), now, id, workspace, user, conversation, now).Scan(&tool, &class)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	decision := "deny"
	if allow {
		decision = "allow"
	}
	if err := audit.Record(ctx, tx, audit.Event{Workspace: workspace, Actor: user, Action: audit.AgentToolApprovalAnswered,
		TargetType: audit.TargetConversation, Target: conversation,
		Details: audit.Details{"class": class, "tool": tool, "decision": decision}}); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Store) Claim(ctx context.Context, c Call) error {
	_, err := s.Use(ctx, c)
	return err
}

func (s *Store) Use(ctx context.Context, c Call) (string, error) {
	hash, err := CallHash(c.Tool, c.Args)
	if err != nil {
		return "", ErrNotValid
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback() }()
	targets, err := Targets(ctx, tx, c.Args)
	if errors.Is(err, ErrShape) {
		return "", ErrNotValid
	}
	if err != nil {
		return "", err
	}
	var id string
	err = tx.QueryRowContext(ctx, claimQuery, c.Workspace, c.User, c.Conversation, c.Tool, hash, targets, s.clock().UnixMilli()).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotValid
	}
	if err != nil {
		return "", err
	}
	return id, tx.Commit()
}

func (s *Store) Holds(ctx context.Context, id string, c Call, sameTargets bool) error {
	hash, err := CallHash(c.Tool, c.Args)
	if err != nil {
		return ErrNotValid
	}
	targets := ""
	if sameTargets {
		if targets, err = Targets(ctx, s.db, c.Args); errors.Is(err, ErrShape) {
			return ErrNotValid
		} else if err != nil {
			return err
		}
	}
	check := 0
	if sameTargets {
		check = 1
	}
	err = s.db.QueryRowContext(ctx, holdsQuery, id, c.Workspace, c.User, c.Conversation, c.Tool, hash, check, targets).Scan(new(int))
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotValid
	}
	return err
}

func (s *Store) Retire(ctx context.Context, conversation int64) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, retireReturningQuery, conversation, s.clock().UnixMilli())
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var classes []string
	for rows.Next() {
		var class string
		if err := rows.Scan(&class); err != nil {
			return nil, err
		}
		classes = append(classes, class)
	}
	return classes, rows.Err()
}

func (s *Store) Expire(ctx context.Context, conversation int64) (int64, error) {
	res, err := s.db.ExecContext(ctx, retireExpiredQuery, conversation, s.clock().UnixMilli())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *Store) State(ctx context.Context, workspace, user, conversation int64, id string) (State, error) {
	var state State
	var expires int64
	err := s.db.QueryRowContext(ctx, `SELECT state, expires_at FROM agent_tool_approvals
		WHERE id = ? AND workspace_id = ? AND user_id = ? AND conversation_id = ?`, id, workspace, user, conversation).Scan(&state, &expires)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	if (state == Pending || state == Allowed) && expires <= s.clock().UnixMilli() {
		return Expired, nil
	}
	return state, nil
}
