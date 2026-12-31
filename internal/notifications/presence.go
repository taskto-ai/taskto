package notifications

import (
	"context"
	"errors"
	"log/slog"
	"time"
)

const presenceBeat = 25 * time.Second

type frontRecord struct {
	stored bool
	until  time.Time
}

func (s *Service) Foreground(user, id int64, tab string, seq int64, visible bool) {
	c := chat{user, id}
	s.reportTab(c, tab, seq, visible)
	if err := s.keepFront(context.Background(), c); err != nil {
		slog.Warn("notifications: recording that a chat is in front; it is tried again", "conversation", id, "err", err)
	}
}

func (s *Service) reportTab(c chat, tab string, seq int64, visible bool) {
	p := &s.permissions
	p.mu.Lock()
	defer p.mu.Unlock()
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
	now := s.clock()
	if previous.visible {
		p.leftFront(c, earlier(now, previous.until))
	}
	p.front[c][tab] = tabPresence{seq: seq, visible: visible, until: now.Add(presenceBeat)}
}

func earlier(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func (p *permissions) leftFront(c chat, at time.Time) {
	if p.fronts == nil {
		p.fronts = make(map[chat]frontRecord)
	}
	record := p.fronts[c]
	if at.After(record.until) {
		record.until = at
		p.fronts[c] = record
	}
}

func (s *Service) expireTabs() {
	p := &s.permissions
	p.mu.Lock()
	defer p.mu.Unlock()
	now := s.clock()
	for c, tabs := range p.front {
		for tab, report := range tabs {
			if report.until.After(now) {
				continue
			}
			if report.visible {
				p.leftFront(c, report.until)
			}
			delete(tabs, tab)
		}
		if len(tabs) == 0 {
			delete(p.front, c)
		}
	}
}

func (s *Service) keepFronts(ctx context.Context) error {
	s.expireTabs()
	p := &s.permissions
	p.mu.Lock()
	chats := make(map[chat]bool, len(p.fronts))
	for c := range p.fronts {
		chats[c] = true
	}
	for c := range p.front {
		chats[c] = true
	}
	p.mu.Unlock()
	var failures error
	for c := range chats {
		failures = errors.Join(failures, s.keepFront(ctx, c))
	}
	return failures
}

func (s *Service) keepFront(ctx context.Context, c chat) error {
	p := &s.permissions
	p.writes.Lock()
	defer p.writes.Unlock()
	s.expireTabs()
	front := s.inFront(c)
	p.mu.Lock()
	record := p.fronts[c]
	p.mu.Unlock()
	if front == record.stored && (front || record.until.IsZero()) {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, permissionReadTimeout)
	defer cancel()
	var until int64
	if !record.until.IsZero() {
		until = record.until.UnixMilli()
	}
	if _, err := s.db.ExecContext(ctx, `
		INSERT INTO conversation_run_state (conversation_id, in_front, front_until)
		SELECT id, ?1, ?2 FROM conversations WHERE id = ?3 AND owner_id = ?4
		ON CONFLICT DO UPDATE SET in_front = excluded.in_front, front_until = max(front_until, excluded.front_until)`,
		front, until, c.id, c.user); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.fronts == nil {
		p.fronts = make(map[chat]frontRecord)
	}
	current := p.fronts[c]
	if current.until.Equal(record.until) {
		current.until = time.Time{}
	}
	current.stored = front
	p.fronts[c] = current
	if !current.stored && current.until.IsZero() {
		delete(p.fronts, c)
	}
	return nil
}

func (s *Service) endOldFronts(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `UPDATE conversation_run_state SET in_front = 0, front_until = max(front_until, ?) WHERE in_front = 1`, s.clock().UnixMilli())
	return err
}
