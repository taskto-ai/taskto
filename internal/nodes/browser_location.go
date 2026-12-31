package nodes

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/browser"
)

const computerPredicateSQL = `n.confirmed_at IS NOT NULL AND n.removed_at IS NULL AND n.identity=u.cli_identity`

var (
	errNodeNotFound     = apierr.New(http.StatusNotFound, apierr.CodeNodeNotFound, "not found")
	errNodeGone         = apierr.New(http.StatusConflict, apierr.CodeBrowserNodeGone, "the computer the browser ran on was removed: choose where it runs again")
	errWorkspaceNotKept = apierr.New(http.StatusConflict, apierr.CodeNodeWorkspaceRemoved, "this computer no longer serves this workspace")
	errChoiceMoved      = apierr.New(http.StatusConflict, apierr.CodeBrowserLocationMoved, "the choice of where the browser runs changed while it was working")
	errNodeOffline      = apierr.New(http.StatusServiceUnavailable, apierr.CodeBrowserNodeOffline, "the computer the browser runs on isn't connected: check that it is on and online")
)

type choiceEpochs struct{ by sync.Map }

func (c *choiceEpochs) of(user int64) *atomic.Uint64 {
	v, _ := c.by.LoadOrStore(user, new(atomic.Uint64))
	return v.(*atomic.Uint64)
}

type Computer = browser.Computer

type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (s *Service) BrowserLocation(ctx context.Context, user int64) (browser.Location, error) {
	var id int64
	var name string
	var live bool
	err := s.db.QueryRowContext(ctx, `SELECT l.node_id,n.name,`+computerPredicateSQL+` FROM browser_locations l JOIN nodes n ON n.id=l.node_id AND n.user_id=l.user_id JOIN users u ON u.id=l.user_id WHERE l.user_id=?`, user).Scan(&id, &name, &live)
	if errors.Is(err, sql.ErrNoRows) {
		return browser.Location{Kind: browser.OnServer}, nil
	}
	if err != nil {
		return browser.Location{}, err
	}
	return browser.Location{Kind: browser.OnComputer, NodeID: id, Name: name, Online: live && s.reg.Client(user, id) != nil, Gone: !live}, nil
}

func (s *Service) BrowserNode(ctx context.Context, user, workspace int64) (Computer, bool, error) {
	var c Computer
	var usable, live bool
	var workspaces string
	err := s.db.QueryRowContext(ctx, `SELECT l.node_id,n.name,u.disabled_at IS NULL AND NOT EXISTS (SELECT 1 FROM account_deletions d WHERE d.user_id=u.id),`+computerPredicateSQL+`,(SELECT json_group_array(workspace_id) FROM (SELECT workspace_id FROM node_workspaces w WHERE w.node_id=n.id AND w.user_id=n.user_id ORDER BY workspace_id)) FROM browser_locations l JOIN nodes n ON n.id=l.node_id AND n.user_id=l.user_id JOIN users u ON u.id=l.user_id WHERE l.user_id=?`, user).Scan(&c.ID, &c.Name, &usable, &live, &workspaces)
	if errors.Is(err, sql.ErrNoRows) {
		return Computer{}, false, nil
	}
	if err != nil {
		return Computer{}, false, err
	}
	if !usable {
		return Computer{}, true, errNodeNotFound
	}
	if !live {
		return Computer{}, true, errNodeGone
	}
	if err = json.Unmarshal([]byte(workspaces), &c.Workspaces); err != nil {
		return Computer{}, true, err
	}
	if len(c.Workspaces) == 0 || (workspace != 0 && !slices.Contains(c.Workspaces, workspace)) {
		return Computer{}, true, errWorkspaceNotKept
	}
	c.Online = s.reg.Client(user, c.ID) != nil
	return c, true, nil
}

func (s *Service) CheckBrowserComputer(ctx context.Context, user, node int64) error {
	return chooseCheck(ctx, s.db, user, node)
}

func chooseCheck(ctx context.Context, q rowQuerier, user, node int64) error {
	var one int
	err := q.QueryRowContext(ctx, `SELECT 1 FROM nodes n JOIN users u ON u.id=n.user_id WHERE n.id=? AND n.user_id=? AND `+computerPredicateSQL+` AND u.disabled_at IS NULL AND NOT EXISTS (SELECT 1 FROM account_deletions d WHERE d.user_id=u.id) AND EXISTS (SELECT 1 FROM node_workspaces w WHERE w.node_id=n.id AND w.user_id=n.user_id)`, node, user).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return errNodeNotFound
	}
	return err
}

func (s *Service) ChooseBrowserComputer(ctx context.Context, tx *sql.Tx, user, node int64) error {
	if err := chooseCheck(ctx, tx, user, node); err != nil {
		return err
	}
	var current int64
	err := tx.QueryRowContext(ctx, `SELECT node_id FROM browser_locations WHERE user_id=?`, user).Scan(&current)
	if err == nil && current == node {
		return nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	s.choices.of(user).Add(1)
	if _, err = tx.ExecContext(ctx, `INSERT INTO browser_locations(user_id,node_id,set_at) VALUES(?,?,?) ON CONFLICT(user_id) DO UPDATE SET node_id=excluded.node_id,set_at=excluded.set_at`, user, node, s.now().UnixMilli()); err != nil {
		return err
	}
	return audit.Record(ctx, tx, audit.Event{Actor: user, Action: audit.BrowserLocationChanged, TargetType: audit.TargetNode, Target: node, Details: audit.Details{"on_computer": true}})
}

func (s *Service) ChooseBrowserServer(ctx context.Context, user int64) error {
	return s.write(ctx, func(tx *sql.Tx) error {
		var left int64
		err := tx.QueryRowContext(ctx, `DELETE FROM browser_locations WHERE user_id=? RETURNING node_id`, user).Scan(&left)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Actor: user, Action: audit.BrowserLocationChanged, TargetType: audit.TargetNode, Target: left, Details: audit.Details{"on_computer": false}})
	})
}

type checkedTransport struct {
	check func(ctx context.Context) error
	to    *NodeClient
}

func (t checkedTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := t.check(req.Context()); err != nil {
		return nil, &browser.Withdrawn{Err: err}
	}
	gate := &beforeBody{check: func() error { return t.check(req.Context()) }}
	if req.Body != nil {
		req.Body = io.NopCloser(io.MultiReader(gate, req.Body))
	}
	res, err := t.to.RoundTrip(req)
	if err != nil {
		if !gate.passed.Load() && !errors.As(err, new(*browser.Withdrawn)) {
			err = &browser.Withdrawn{Err: browser.ErrNodeOffline}
		}
		return nil, err
	}
	res.Body = &checkedBody{ReadCloser: res.Body, check: func() error { return t.check(req.Context()) }}
	return res, nil
}

type checkedBody struct {
	io.ReadCloser
	check func() error
}

func (b *checkedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if errors.Is(err, io.EOF) {
		if cerr := b.check(); cerr != nil {
			return 0, &browser.Withdrawn{Err: cerr, Sent: true}
		}
	}
	return n, err
}

type beforeBody struct {
	check  func() error
	passed atomic.Bool
}

func (g *beforeBody) Read([]byte) (int, error) {
	if err := g.check(); err != nil {
		return 0, &browser.Withdrawn{Err: err}
	}
	g.passed.Store(true)
	return 0, io.EOF
}

func (s *Service) BrowserRemote(ctx context.Context, user, workspace, node int64) (browser.Browsers, error) {
	client := s.reg.Client(user, node)
	if client == nil {
		return nil, errNodeOffline
	}
	epoch := s.choices.of(user).Load()
	check := func(ctx context.Context) error { return s.selectionHolds(ctx, user, workspace, node, epoch, client) }
	return browser.NewRemoteWith(&http.Client{Transport: checkedTransport{check: check, to: client}}).WithOwn(s.own), nil
}

func (s *Service) selectionHolds(ctx context.Context, user, workspace, node int64, epoch uint64, client *NodeClient) error {
	c, chosen, err := s.BrowserNode(ctx, user, workspace)
	switch {
	case err != nil:
		return err
	case !chosen || c.ID != node || s.choices.of(user).Load() != epoch:
		return errChoiceMoved
	}
	if now := s.reg.Client(user, node); now == nil || now.conn != client.conn {
		return errNodeOffline
	}
	return nil
}
