package cliaccounts

import (
	"context"
	"log/slog"
	"time"

	"taskto.ai/taskto/internal/cliowner"
)

const (
	reapEvery   = 15 * time.Second
	reapPass    = time.Minute
	reapPerNode = 16
)

const owedStop = `t.stop_confirmed_at IS NULL AND (t.end_kind IS NOT NULL AND t.end_kind <> 'done' OR t.start_unknown = 1)`

type owedNode struct {
	node, user int64
	identity   string
}

func (s *Service) StartStopReaper() {
	s.mu.Lock()
	select {
	case <-s.closing:
		s.mu.Unlock()
		return
	default:
	}
	if s.reaping {
		s.mu.Unlock()
		return
	}
	s.reaping = true
	s.wg.Add(1)
	s.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		defer s.wg.Done()
		defer cancel()
		go func() {
			select {
			case <-s.closing:
				cancel()
			case <-ctx.Done():
			}
		}()
		tick := time.NewTicker(s.reapEvery)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				s.reapStops(ctx)
			}
		}
	}()
}

func (s *Service) owedNodes(ctx context.Context) ([]owedNode, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT n.id, n.user_id, n.identity FROM node_turns t
		JOIN nodes n ON n.id = t.node_id AND n.user_id = t.user_id WHERE `+owedStop+` ORDER BY n.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []owedNode
	for rows.Next() {
		var n owedNode
		if err := rows.Scan(&n.node, &n.user, &n.identity); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rows.Err()
}

func (s *Service) owedRows(ctx context.Context, n owedNode) ([]nodeRow, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+nodeRowColumns+` FROM node_turns t WHERE t.node_id = ? AND t.user_id = ? AND `+owedStop+`
		ORDER BY t.ended_at LIMIT ?`, n.node, n.user, reapPerNode)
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

func (s *Service) reapStops(ctx context.Context) {
	link, ok := s.nodes.(NodeLink)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, reapPass)
	defer cancel()
	nodes, err := s.owedNodes(ctx)
	if err != nil {
		slog.WarnContext(ctx, "cli turn: listing the stops still owed", "err", err)
		return
	}
	start := s.reapCursor
	for i := range nodes {
		n := nodes[(start+i)%len(nodes)]
		s.reapCursor = (start + i + 1) % len(nodes)
		if ctx.Err() != nil {
			return
		}
		if !s.nodeOnline(n.node) {
			continue
		}
		remote, err := link.Remote(n.user, n.node)
		if err != nil || remote == nil {
			continue
		}
		owed, err := s.owedRows(ctx, n)
		if err != nil {
			continue
		}
		acct := cliowner.Account{User: n.user, Identity: n.identity}
		for _, row := range owed {
			if _, err := s.stopOn(ctx, remote, acct, row); err != nil {
				break
			}
		}
	}
}
