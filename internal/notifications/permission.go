package notifications

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"sync"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/cliworker"
)

const KindPermission = "conversation_permission"

const permissionReadTimeout = 3 * time.Second

type PermissionSource interface {
	PermissionOwner(context.Context, access.Querier, int64, int64) (int64, int64, error)
	QuestionsRead(context.Context, int64, int64) ([]cliworker.PermissionRequest, bool, error)
}

type chat struct{ user, id int64 }

type tabPresence struct {
	seq     int64
	visible bool
	until   time.Time
}

type permissions struct {
	source PermissionSource
	mu     sync.Mutex
	active map[chat]int
	front  map[chat]map[string]tabPresence
}

func (s *Service) SetPermissions(source PermissionSource) {
	s.permissions.source = source
}

func (s *Service) WatchPermissions(user, id int64) func() {
	p := &s.permissions
	c := chat{user, id}
	p.mu.Lock()
	if p.active == nil {
		p.active = make(map[chat]int)
	}
	p.active[c]++
	p.mu.Unlock()
	return func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.active[c]--
		if p.active[c] <= 0 {
			delete(p.active, c)
		}
	}
}

func (s *Service) Foreground(user, id int64, tab string, seq int64, visible bool) {
	p := &s.permissions
	p.mu.Lock()
	defer p.mu.Unlock()
	c := chat{user, id}
	if p.front == nil {
		p.front = make(map[chat]map[string]tabPresence)
	}
	if p.front[c] == nil {
		p.front[c] = make(map[string]tabPresence)
	}
	previous, known := p.front[c][tab]
	if seq <= previous.seq || !known && len(p.front[c]) >= 32 {
		return
	}
	p.front[c][tab] = tabPresence{seq: seq, visible: visible, until: s.clock().Add(25 * time.Second)}
}

func (s *Service) inFront(c chat) bool {
	p := &s.permissions
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, report := range p.front[c] {
		if report.visible && report.until.After(s.clock()) {
			return true
		}
	}
	return false
}

func (s *Service) permissionLoop(ctx context.Context) {
	if s.permissions.source == nil {
		return
	}
	tick := time.NewTicker(4 * time.Second)
	defer tick.Stop()
	for {
		if err := s.CheckPermissions(ctx); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "checking for permission questions", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

func (s *Service) CheckPermissions(ctx context.Context) error {
	p := &s.permissions
	targets := make(map[chat]bool)
	p.mu.Lock()
	for c := range p.active {
		targets[c] = true
	}
	for c, tabs := range p.front {
		for tab, report := range tabs {
			if !report.until.After(s.clock()) {
				delete(tabs, tab)
			}
		}
		if len(tabs) == 0 {
			delete(p.front, c)
		}
	}
	p.mu.Unlock()
	rows, err := s.db.QueryContext(ctx, `SELECT user_id,conversation_id FROM agent_tool_approvals WHERE state='pending' AND expires_at>?
 UNION SELECT user_id,conversation_id FROM node_tool_approvals WHERE state='pending' AND expires_at>?
 UNION SELECT user_id,conversation_id FROM node_turns WHERE ended_at IS NULL`, s.clock().UnixMilli(), s.clock().UnixMilli())
	if err != nil {
		return err
	}
	for rows.Next() {
		var c chat
		if err = rows.Scan(&c.user, &c.id); err != nil {
			rows.Close()
			return err
		}
		targets[c] = true
	}
	if err = errors.Join(rows.Err(), rows.Close()); err != nil {
		return err
	}
	var failures error
	for c := range targets {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if s.inFront(c) {
			continue
		}
		questions := s.readPermissions(ctx, c, time.Now().Add(permissionReadTimeout))
		for key, expiry := range questions.keys {
			if err = s.addPermission(ctx, c, key, expiry); err != nil {
				failures = errors.Join(failures, err)
			}
		}
	}
	return failures
}

type pendingQuestions struct {
	keys  map[string]*time.Time
	whole bool
}

func (s *Service) readPermissions(ctx context.Context, c chat, deadline time.Time) pendingQuestions {
	if s.permissions.source == nil {
		return pendingQuestions{}
	}
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	qs, whole, err := s.permissions.source.QuestionsRead(ctx, c.user, c.id)
	if err != nil {
		return pendingQuestions{}
	}
	result := pendingQuestions{keys: make(map[string]*time.Time), whole: whole}
	for _, q := range qs {
		if q.ID == "" || q.ExpiresAt != nil && !q.ExpiresAt.After(s.clock()) {
			continue
		}
		key := fmt.Sprintf("%d:%x", c.id, sha256.Sum256([]byte(q.Turn+"\x00"+q.ID)))
		result.keys[key] = q.ExpiresAt
	}
	return result
}

func (s *Service) addPermission(ctx context.Context, c chat, key string, expiry *time.Time) error {
	var exists bool
	if err := s.db.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM notifications WHERE user_id=? AND kind=? AND dedupe_key=?)", c.user, KindPermission, key).Scan(&exists); err != nil || exists {
		return err
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		ws, agent, err := s.permissions.source.PermissionOwner(ctx, tx, c.user, c.id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if ws == 0 || agent == 0 || s.inFront(c) || expiry != nil && !expiry.After(s.clock()) {
			return nil
		}
		return Add(ctx, tx, Notice{UserID: c.user, WorkspaceID: ws, Kind: KindPermission, Ref: Ref{Conversation: c.id, ConversationRuntime: agent}, DedupeKey: key})
	})
}

func (r *reader) permission(ctx context.Context, n stored) (map[string]string, Target, bool, error) {
	c := chat{r.userID, n.ref.Conversation}
	if r.s.permissions.source == nil {
		return nil, Target{}, false, nil
	}
	ws, agent, err := r.s.permissions.source.PermissionOwner(ctx, r.db, c.user, c.id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, Target{}, false, nil
	}
	if err != nil || ws != n.workspaceID || agent != n.ref.ConversationRuntime || n.userID != r.userID {
		return nil, Target{}, false, err
	}
	target := Target{Section: "conversations", Item: strconv.FormatInt(c.id, 10)}
	if _, inTx := r.db.(*sql.Tx); inTx {
		return nil, target, true, nil
	}
	var key string
	err = r.db.QueryRowContext(ctx, "SELECT dedupe_key FROM notifications WHERE id=? AND user_id=? AND kind=?", n.id, c.user, KindPermission).Scan(&key)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, Target{}, false, nil
	}
	if err != nil {
		return nil, Target{}, false, err
	}
	if r.pending == nil {
		r.pending = make(map[chat]pendingQuestions)
		r.permissionDeadline = time.Now().Add(permissionReadTimeout)
	}
	qs, read := r.pending[c]
	if !read && time.Now().Before(r.permissionDeadline) {
		qs = r.s.readPermissions(ctx, c, r.permissionDeadline)
		r.pending[c] = qs
	}
	state := "waiting"
	if expiry, present := qs.keys[key]; !present || expiry != nil && !expiry.After(r.s.clock()) {
		state = "closed"
		if !qs.whole {
			state = "unknown"
		}
	}
	return map[string]string{"state": state}, target, true, nil
}

func (r *reader) permissionWaiting(ctx context.Context, n stored) (bool, error) {
	c := chat{n.userID, n.ref.Conversation}
	if r.s.inFront(c) {
		return false, nil
	}
	params, _, ok, err := r.permission(ctx, n)
	if err != nil || !ok || r.s.inFront(c) {
		return false, err
	}
	if params["state"] == "unknown" {
		return false, errors.New("permission question could not be checked")
	}
	return params["state"] == "waiting", nil
}
