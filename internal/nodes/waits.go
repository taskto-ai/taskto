package nodes

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/notifications"
	"taskto.ai/taskto/internal/schedule"
)

const (
	KindWake       schedule.Kind = "node.wake"
	KindWaitExpire schedule.Kind = "node.wait-expire"

	MaxOpenWaits     = 20
	DefaultWaitHours = 24
	MinWaitHours     = 1
	MaxWaitHours     = 72
	MaxWaitContent   = 32 << 10

	waitExpireKey = "waits:"
)

var (
	ErrWaitLimit       = errors.New("nodes: twenty waiting messages are open")
	ErrWaitUnavailable = errors.New("nodes: this conversation can't wait for this computer")
	ErrWaitNotFound    = errors.New("nodes: no such waiting message")
	ErrWaitInvalid     = errors.New("nodes: the waiting message is not valid")
	ErrWakeRefused     = errors.New("nodes: the conversation refused the waiting message")
	errWaitNotLive     = errors.New("nodes: the waiting message no longer holds")
	errJobAway         = errors.New("nodes: the computer is not connected")
)

type WakeTarget struct {
	Provider string
	Account  string
}

type WakeSender interface {
	SendForOwner(ctx context.Context, owner, workspace, conversation int64, content, requestID string, guard func(context.Context, WakeTarget) error) error
	SendPlainForOwner(ctx context.Context, owner, workspace, conversation int64, content, requestID string, guard func(context.Context, WakeTarget) error) error
	OfflineMessage(ctx context.Context, owner, workspace, conversation, entry int64) (string, error)
}

func (s *Service) SetWakeSender(sender WakeSender) { s.sender.Store(&sender) }

type NodeWait struct {
	ID           int64  `json:"id"`
	Node         int64  `json:"node"`
	NodeName     string `json:"node_name"`
	Workspace    int64  `json:"workspace"`
	Conversation int64  `json:"conversation"`
	Entry        int64  `json:"entry"`
	CreatedAt    string `json:"created_at"`
	ExpiresAt    string `json:"expires_at"`
}

type NodeWaitOffer struct {
	Node int64  `json:"node"`
	Name string `json:"name"`
}

type NodeWaitList struct {
	Waits []NodeWait     `json:"waits" apitypes:"nonnull"`
	Offer *NodeWaitOffer `json:"offer"`
}

type WaitRequest struct {
	Workspace    int64  `json:"workspace"`
	Conversation int64  `json:"conversation"`
	Entry        int64  `json:"entry"`
	Content      string `json:"content"`
	Hours        int    `json:"hours"`
}

type placement struct {
	node, account, generation int64
	name                      string
}

func (s *Service) placementOf(ctx context.Context, q rowQuerier, user, workspace, conversation int64) (placement, error) {
	var p placement
	var node sql.NullInt64
	var name sql.NullString
	var state string
	err := q.QueryRowContext(ctx, `SELECT a.node_id, a.id, a.generation, a.state, n.name
		FROM cli_sessions s JOIN cli_accounts a ON a.id=s.account_id LEFT JOIN nodes n ON n.id=a.node_id
		JOIN conversations c ON c.id=s.conversation_id
		WHERE s.conversation_id=? AND c.owner_id=? AND c.workspace_id=? AND a.user_id=?
		ORDER BY s.used DESC LIMIT 1`, conversation, user, workspace, user).Scan(&node, &p.account, &p.generation, &state, &name)
	if errors.Is(err, sql.ErrNoRows) || err == nil && (!node.Valid || state != "connected") {
		return placement{}, ErrWaitUnavailable
	}
	p.node, p.name = node.Int64, name.String
	return p, err
}

func (s *Service) offerFor(ctx context.Context, user, workspace, conversation int64) (*NodeWaitOffer, error) {
	p, err := s.placementOf(ctx, s.db, user, workspace, conversation)
	if errors.Is(err, ErrWaitUnavailable) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if s.reg.Live(p.node) {
		return nil, nil
	}
	reason, err := s.waitHolds(ctx, s.db, waitRow{user: user, node: p.node, workspace: workspace, conversation: conversation, account: p.account, generation: p.generation})
	if err != nil || reason != "" {
		return nil, err
	}
	return &NodeWaitOffer{Node: p.node, Name: p.name}, nil
}

func (s *Service) Waits(ctx context.Context, user, workspace, conversation int64) (NodeWaitList, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT w.id, w.node_id, n.name, w.workspace_id, w.conversation_id, w.entry, w.created_at, w.expires_at
		FROM node_waits w JOIN nodes n ON n.id=w.node_id
		WHERE w.user_id=? AND w.state IN ('open','sending') AND (?=0 OR w.conversation_id=?) ORDER BY w.id`, user, conversation, conversation)
	if err != nil {
		return NodeWaitList{}, err
	}
	defer rows.Close()
	list := NodeWaitList{Waits: []NodeWait{}}
	for rows.Next() {
		var w NodeWait
		var created, expires int64
		if err := rows.Scan(&w.ID, &w.Node, &w.NodeName, &w.Workspace, &w.Conversation, &w.Entry, &created, &expires); err != nil {
			return NodeWaitList{}, err
		}
		w.CreatedAt, w.ExpiresAt = stampOf(created), stampOf(expires)
		list.Waits = append(list.Waits, w)
	}
	if err := rows.Err(); err != nil {
		return NodeWaitList{}, err
	}
	if conversation != 0 && workspace != 0 {
		if list.Offer, err = s.offerFor(ctx, user, workspace, conversation); err != nil {
			return NodeWaitList{}, err
		}
	}
	return list, nil
}

func stampOf(ms int64) string { return time.UnixMilli(ms).UTC().Format(time.RFC3339) }

func (s *Service) CreateWait(ctx context.Context, user, node int64, req WaitRequest) (NodeWait, error) {
	hours := req.Hours
	if hours == 0 {
		hours = DefaultWaitHours
	}
	if hours < MinWaitHours || hours > MaxWaitHours || req.Entry < 0 || req.Content == "" || len(req.Content) > MaxWaitContent {
		return NodeWait{}, ErrWaitInvalid
	}
	sender := s.sender.Load()
	if sender == nil || *sender == nil {
		return NodeWait{}, errors.New("nodes: the conversations are not ready to take a waiting message")
	}
	message, err := (*sender).OfflineMessage(ctx, user, req.Workspace, req.Conversation, req.Entry)
	if err != nil {
		return NodeWait{}, err
	}
	if message != req.Content {
		return NodeWait{}, ErrWaitInvalid
	}
	var out NodeWait
	err = s.write(ctx, func(tx *sql.Tx) error {
		if _, err := active(ctx, tx, user); err != nil {
			return err
		}
		p, err := s.placementOf(ctx, tx, user, req.Workspace, req.Conversation)
		if err != nil {
			return err
		}
		if p.node != node || s.reg.Live(node) {
			return ErrWaitUnavailable
		}
		w := waitRow{user: user, node: node, workspace: req.Workspace, conversation: req.Conversation, account: p.account, generation: p.generation}
		if reason, err := s.waitHolds(ctx, tx, w); err != nil || reason != "" {
			if err == nil {
				err = ErrWaitUnavailable
			}
			return err
		}
		var open int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM node_waits WHERE user_id=? AND state IN ('open','sending')`, user).Scan(&open); err != nil {
			return err
		}
		now := s.now().UnixMilli()
		var id int64
		err = tx.QueryRowContext(ctx, `SELECT id FROM node_waits WHERE conversation_id=? AND entry=? AND state IN ('open','sending')`, req.Conversation, req.Entry).Scan(&id)
		switch {
		case err == nil:
			return s.waitIn(ctx, tx, id, user, &out)
		case !errors.Is(err, sql.ErrNoRows):
			return err
		case open >= MaxOpenWaits:
			return ErrWaitLimit
		}
		expires := time.UnixMilli(now).Add(time.Duration(hours) * time.Hour).UnixMilli()
		res, err := tx.ExecContext(ctx, `INSERT INTO node_waits(user_id,node_id,workspace_id,conversation_id,account_id,generation,entry,content,created_at,expires_at) VALUES(?,?,?,?,?,?,?,?,?,?)`,
			user, node, req.Workspace, req.Conversation, p.account, p.generation, req.Entry, req.Content, now, expires)
		if err != nil {
			return err
		}
		if id, err = res.LastInsertId(); err != nil {
			return err
		}
		if err := audit.Record(ctx, tx, audit.Event{Workspace: req.Workspace, Actor: user, Action: audit.NodeWaitCreated, TargetType: audit.TargetNode, Target: node}); err != nil {
			return err
		}
		if err := s.armWaitExpiry(ctx, tx, user, req.Workspace); err != nil {
			return err
		}
		return s.waitIn(ctx, tx, id, user, &out)
	})
	return out, err
}

func (s *Service) waitIn(ctx context.Context, tx *sql.Tx, id, user int64, out *NodeWait) error {
	var created, expires int64
	err := tx.QueryRowContext(ctx, `SELECT w.id, w.node_id, n.name, w.workspace_id, w.conversation_id, w.entry, w.created_at, w.expires_at
		FROM node_waits w JOIN nodes n ON n.id=w.node_id WHERE w.id=? AND w.user_id=?`, id, user).Scan(&out.ID, &out.Node, &out.NodeName, &out.Workspace, &out.Conversation, &out.Entry, &created, &expires)
	out.CreatedAt, out.ExpiresAt = stampOf(created), stampOf(expires)
	return err
}

func (s *Service) CancelWait(ctx context.Context, user, node, id int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		var workspace int64
		err := tx.QueryRowContext(ctx, `UPDATE node_waits SET state='canceled', content='', ended_at=?, reason='canceled'
			WHERE id=? AND user_id=? AND node_id=? AND state='open' RETURNING workspace_id`, s.now().UnixMilli(), id, user, node).Scan(&workspace)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrWaitNotFound
		}
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Workspace: workspace, Actor: user, Action: audit.NodeWaitCanceled, TargetType: audit.TargetNode, Target: node})
	})
}

type waitRow struct {
	id, user, node, workspace, conversation, account, generation int64
	content                                                      string
	expires                                                      int64
}

const cliProviderPrefix = "cli-"

const (
	reasonAccount   = "account"
	reasonWorkspace = "workspace"
	reasonPlacement = "placement"
)

func (s *Service) waitHolds(ctx context.Context, q rowQuerier, w waitRow) (string, error) {
	var admissible, workspaceOn, slot, moved bool
	err := q.QueryRowContext(ctx, `SELECT
		EXISTS (SELECT 1 FROM node_turn_admissible a WHERE a.node_id=?1 AND a.user_id=?2 AND a.workspace_id=?3 AND a.conversation_id=?4),
		EXISTS (SELECT 1 FROM workspaces x JOIN node_workspaces g ON g.workspace_id=x.id AND g.node_id=?1 AND g.user_id=?2
			JOIN memberships m ON m.workspace_id=x.id AND m.user_id=?2 WHERE x.id=?3 AND x.nodes='allowed'),
		EXISTS (SELECT 1 FROM cli_accounts a WHERE a.id=?5 AND a.generation=?6 AND a.node_id=?1 AND a.user_id=?2 AND a.state='connected'),
		COALESCE((SELECT s.account_id<>?5 FROM cli_sessions s WHERE s.conversation_id=?4 ORDER BY s.used DESC LIMIT 1), 0)`,
		w.node, w.user, w.workspace, w.conversation, w.account, w.generation).Scan(&admissible, &workspaceOn, &slot, &moved)
	if err != nil {
		return "", err
	}
	switch {
	case !admissible:
		return reasonAccount, nil
	case !workspaceOn:
		return reasonWorkspace, nil
	case !slot || moved:
		return reasonPlacement, nil
	}
	return "", nil
}

func (s *Service) selectionOf(ctx context.Context, q rowQuerier, account int64) (cli, selection string, err error) {
	var slot sql.NullInt64
	var generation int64
	if err := q.QueryRowContext(ctx, `SELECT cli, slot, generation FROM cli_accounts WHERE id=?`, account).Scan(&cli, &slot, &generation); err != nil {
		return "", "", err
	}
	if !slot.Valid || generation <= 0 {
		return cli, "", nil
	}
	handle := cli
	if slot.Int64 > 1 {
		handle += "-" + strconv.FormatInt(slot.Int64, 10)
	}
	return cli, handle + "." + strconv.FormatInt(generation, 10), nil
}

func (s *Service) targetHolds(ctx context.Context, q rowQuerier, w waitRow, target WakeTarget) (string, error) {
	return s.targetMatches(ctx, q, w, target, false)
}

func (s *Service) targetMatches(ctx context.Context, q rowQuerier, w waitRow, target WakeTarget, named bool) (string, error) {
	cli, selection, err := s.selectionOf(ctx, q, w.account)
	if err != nil {
		return "", err
	}
	switch {
	case target.Provider != cliProviderPrefix+cli:
		return reasonPlacement, nil
	case target.Account == "" && named, target.Account != "" && target.Account != selection:
		return reasonPlacement, nil
	}
	return "", nil
}

func (s *Service) endWait(ctx context.Context, tx *sql.Tx, id int64, state, reason string) (bool, error) {
	res, err := tx.ExecContext(ctx, `UPDATE node_waits SET state=?, content='', ended_at=?, reason=? WHERE id=? AND state IN ('open','sending')`, state, s.now().UnixMilli(), reason, id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func (s *Service) armWaitExpiry(ctx context.Context, tx *sql.Tx, user, workspace int64) error {
	if s.sched == nil {
		return nil
	}
	var at int64
	err := tx.QueryRowContext(ctx, `SELECT expires_at FROM node_waits WHERE user_id=? AND workspace_id=? AND state IN ('open','sending') ORDER BY expires_at, id LIMIT 1`, user, workspace).Scan(&at)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = s.sched.Reschedule(ctx, tx, schedule.Job{Kind: KindWaitExpire, UserID: user, WorkspaceID: workspace, DedupeKey: waitExpireKey + strconv.FormatInt(workspace, 10), RunAt: time.UnixMilli(at).UTC()})
	if errors.Is(err, schedule.ErrTooMany) {
		slog.Warn("nodes: the expiry of waiting messages could not be queued", "err", err)
		return nil
	}
	return err
}

func (s *Service) waitExpireJob(ctx context.Context, j schedule.Job) error {
	err := s.write(ctx, func(tx *sql.Tx) error {
		if err := s.sched.Claim(ctx, tx, j); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE node_waits SET state='expired', content='', ended_at=?1, reason='expired' WHERE user_id=?2 AND workspace_id=?3 AND state IN ('open','sending') AND expires_at<=?1`, s.now().UnixMilli(), j.UserID, j.WorkspaceID); err != nil {
			return err
		}
		return s.armWaitExpiry(ctx, tx, j.UserID, j.WorkspaceID)
	})
	if errors.Is(err, schedule.ErrClaimLost) {
		return nil
	}
	return err
}

func (s *Service) queueWake(ctx context.Context, node, user int64) {
	if s.sched == nil {
		return
	}
	err := s.write(ctx, func(tx *sql.Tx) error {
		var workspace int64
		err := tx.QueryRowContext(ctx, `SELECT workspace_id FROM node_waits WHERE node_id=? AND user_id=? AND state IN ('open','sending') ORDER BY id LIMIT 1`, node, user).Scan(&workspace)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		body, err := json.Marshal(map[string]int64{"node": node})
		if err != nil {
			return err
		}
		_, err = s.sched.Reschedule(ctx, tx, schedule.Job{Kind: KindWake, UserID: user, WorkspaceID: workspace, DedupeKey: "node:" + strconv.FormatInt(node, 10), Payload: body, RunAt: s.now().UTC()})
		return err
	})
	if err != nil {
		slog.Warn("nodes: waiting messages could not be queued for a computer that connected", "node", node, "err", err)
		return
	}
	s.sched.Wake()
}

func (s *Service) wakeJob(ctx context.Context, j schedule.Job) error {
	var payload map[string]int64
	if err := json.Unmarshal(j.Payload, &payload); err != nil || payload["node"] <= 0 {
		return schedule.Permanent(errors.New("a wake job has no computer"))
	}
	for {
		more, err := s.wakeOne(ctx, j, payload["node"])
		if errors.Is(err, schedule.ErrClaimLost) {
			return nil
		}
		if err != nil || !more {
			return err
		}
	}
}

func (s *Service) wakeOne(ctx context.Context, j schedule.Job, node int64) (bool, error) {
	var w waitRow
	var live bool
	err := s.write(ctx, func(tx *sql.Tx) error {
		if err := s.sched.Claim(ctx, tx, j); err != nil {
			return err
		}
		live = false
		for {
			err := tx.QueryRowContext(ctx, `SELECT id, user_id, node_id, workspace_id, conversation_id, account_id, generation, content, expires_at
				FROM node_waits WHERE node_id=? AND user_id=? AND state IN ('open','sending') ORDER BY id LIMIT 1`, node, j.UserID).
				Scan(&w.id, &w.user, &w.node, &w.workspace, &w.conversation, &w.account, &w.generation, &w.content, &w.expires)
			if errors.Is(err, sql.ErrNoRows) {
				return nil
			}
			if err != nil {
				return err
			}
			if !s.reg.Live(node) {
				return nil
			}
			if w.expires <= s.now().UnixMilli() {
				if _, err := s.endWait(ctx, tx, w.id, "expired", "expired"); err != nil {
					return err
				}
				continue
			}
			reason, err := s.waitHolds(ctx, tx, w)
			if err != nil {
				return err
			}
			if reason != "" {
				if _, err := s.endWait(ctx, tx, w.id, "refused", reason); err != nil {
					return err
				}
				continue
			}
			live = true
			return nil
		}
	})
	if err != nil || !live {
		return false, err
	}
	err = s.deliver(ctx, j, w)
	switch {
	case err == nil, errors.Is(err, errWaitNotLive):
		return true, nil
	case errors.Is(err, ErrWakeRefused):
		return true, s.write(ctx, func(tx *sql.Tx) error {
			if err := s.sched.Claim(ctx, tx, j); err != nil {
				return err
			}
			_, err := s.endWait(ctx, tx, w.id, "refused", "refused")
			return err
		})
	}
	return false, err
}

func (s *Service) deliver(ctx context.Context, j schedule.Job, w waitRow) error {
	sender := s.sender.Load()
	if sender == nil || *sender == nil {
		return errors.New("nodes: the conversations are not ready to take a waiting message")
	}
	guard := func(ctx context.Context, target WakeTarget) error {
		s.at("wake-guard")
		var verdict error
		err := s.write(ctx, func(tx *sql.Tx) error {
			if err := s.sched.Claim(ctx, tx, j); err != nil {
				return err
			}
			var open bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM node_waits WHERE id=? AND state IN ('open','sending') AND expires_at>?)`, w.id, s.now().UnixMilli()).Scan(&open); err != nil {
				return err
			}
			if !open || !s.reg.Live(w.node) {
				verdict = errWaitNotLive
				return nil
			}
			reason, err := s.waitHolds(ctx, tx, w)
			if err != nil {
				return err
			}
			if reason == "" {
				if reason, err = s.targetHolds(ctx, tx, w, target); err != nil {
					return err
				}
			}
			if reason != "" {
				verdict = errWaitNotLive
				_, err = s.endWait(ctx, tx, w.id, "refused", reason)
				return err
			}
			_, err = tx.ExecContext(ctx, `UPDATE node_waits SET state='sending' WHERE id=? AND state='open'`, w.id)
			return err
		})
		if err != nil {
			return err
		}
		return verdict
	}
	err := (*sender).SendForOwner(ctx, w.user, w.workspace, w.conversation, w.content, "node-wait:"+strconv.FormatInt(w.id, 10), guard)
	if err != nil {
		if errors.Is(err, errWaitNotLive) {
			return errWaitNotLive
		}
		return err
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		if err := s.sched.Claim(ctx, tx, j); err != nil {
			return err
		}
		done, err := s.endWait(ctx, tx, w.id, "sent", "")
		if err != nil || !done {
			return err
		}
		return notifications.Add(ctx, tx, notifications.Notice{UserID: w.user, WorkspaceID: w.workspace, Kind: notifications.KindNodeWake,
			Ref: notifications.Ref{Node: w.node, Conversation: w.conversation}, DedupeKey: fmt.Sprintf("wait:%d", w.id)})
	})
}

func (s *Service) reconcileWaits(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT user_id, workspace_id FROM node_waits w WHERE state IN ('open','sending')
		AND NOT EXISTS (SELECT 1 FROM scheduled_jobs j WHERE j.user_id=w.user_id AND j.kind=?1 AND j.dedupe_key=?2||w.workspace_id AND j.state IN ('pending','running'))`, string(KindWaitExpire), waitExpireKey)
	if err != nil {
		return err
	}
	type scope struct{ user, workspace int64 }
	var scopes []scope
	for rows.Next() {
		var one scope
		if err := rows.Scan(&one.user, &one.workspace); err != nil {
			_ = rows.Close()
			return err
		}
		scopes = append(scopes, one)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, one := range scopes {
		if err := s.write(ctx, func(tx *sql.Tx) error { return s.armWaitExpiry(ctx, tx, one.user, one.workspace) }); err != nil {
			return err
		}
	}
	return nil
}
