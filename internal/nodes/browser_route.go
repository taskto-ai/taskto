package nodes

import (
	"context"
	"database/sql"
	"errors"

	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/browser"
)

const routeUsableSQL = computerPredicateSQL + ` AND u.disabled_at IS NULL AND NOT EXISTS (SELECT 1 FROM account_deletions d WHERE d.user_id=u.id) AND EXISTS (SELECT 1 FROM node_workspaces w WHERE w.node_id=n.id AND w.user_id=n.user_id)`

func (s *Service) BrowserRoute(ctx context.Context, user int64) (browser.RouteChoice, error) {
	var c browser.RouteChoice
	err := s.db.QueryRowContext(ctx, `SELECT r.node_id,n.name,`+routeUsableSQL+` FROM browser_routes r JOIN nodes n ON n.id=r.node_id AND n.user_id=r.user_id JOIN users u ON u.id=r.user_id WHERE r.user_id=?`, user).Scan(&c.NodeID, &c.Name, &c.Live)
	if errors.Is(err, sql.ErrNoRows) {
		return browser.RouteChoice{}, nil
	}
	if err != nil {
		return browser.RouteChoice{}, err
	}
	c.Chosen = true
	if c.Live {
		c.Online, c.HomeConnection = s.reg.HomeRoute(user, c.NodeID)
	}
	return c, nil
}

func (s *Service) CheckBrowserRoute(ctx context.Context, user, node int64) error {
	return chooseCheck(ctx, s.db, user, node)
}

func (s *Service) CanRoute(user, node int64) error {
	if !s.HomeReady() {
		return browser.ErrRouteUnavailable
	}
	if online, home := s.reg.HomeRoute(user, node); online && !home {
		return browser.ErrRouteUnavailable
	}
	return nil
}

func (s *Service) HomeReady() bool {
	m := s.home
	m.mu.Lock()
	defer m.mu.Unlock()
	return !m.closed && len(m.listeners) > 0
}

func (s *Service) ChooseBrowserRoute(ctx context.Context, tx *sql.Tx, user, node int64) error {
	if err := chooseCheck(ctx, tx, user, node); err != nil {
		return err
	}
	var current int64
	err := tx.QueryRowContext(ctx, `SELECT node_id FROM browser_routes WHERE user_id=?`, user).Scan(&current)
	if err == nil && current == node {
		return nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO browser_routes(user_id,node_id,set_at) VALUES(?,?,?) ON CONFLICT(user_id) DO UPDATE SET node_id=excluded.node_id,set_at=excluded.set_at`, user, node, s.now().UnixMilli()); err != nil {
		return err
	}
	return audit.Record(ctx, tx, audit.Event{Actor: user, Action: audit.BrowserRouteChanged, TargetType: audit.TargetNode, Target: node, Details: audit.Details{"routed": true}})
}

func (s *Service) RestoreBrowserRoute(ctx context.Context, user, node int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		return s.ChooseBrowserRoute(ctx, tx, user, node)
	})
}

func (s *Service) ClearBrowserRoute(ctx context.Context, user int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		return s.ClearBrowserRouteIn(ctx, tx, user)
	})
}

func (s *Service) ClearBrowserRouteIn(ctx context.Context, tx *sql.Tx, user int64) error {
	var left int64
	err := tx.QueryRowContext(ctx, `DELETE FROM browser_routes WHERE user_id=? RETURNING node_id`, user).Scan(&left)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return audit.Record(ctx, tx, audit.Event{Actor: user, Action: audit.BrowserRouteChanged, TargetType: audit.TargetNode, Target: left, Details: audit.Details{"routed": false}})
}

const routeGrantTries = 4

func (s *Service) BrowserRouteGrant(ctx context.Context, user, node int64, uid uint32, renew bool) (browser.RouteGrant, error) {
	issue := s.HomeGrant
	if renew {
		issue = s.HomeRenew
	}
	for range routeGrantTries {
		g, err := issue(ctx, user, node, uid)
		if err == nil {
			return browser.RouteGrant{Secret: g.Secret, Fingerprint: g.Fingerprint}, nil
		}
		if !errors.Is(err, ErrRefused) {
			return browser.RouteGrant{}, err
		}
		if _, _, rowErr := s.boundedHomeRow(ctx, node, user); rowErr != nil {
			if errors.Is(rowErr, ErrRefused) {
				return browser.RouteGrant{}, browser.ErrRouteNodeGone
			}
			return browser.RouteGrant{}, rowErr
		}
	}
	return browser.RouteGrant{}, browser.ErrRouteUnavailable
}
