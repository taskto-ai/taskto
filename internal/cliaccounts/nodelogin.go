package cliaccounts

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
)

type NodeLink interface {
	Remote(user, node int64) (*cliworker.Remote, error)
}

const healthTTL = time.Minute

type healthEntry struct {
	at   time.Time
	clis map[cliworker.CLI]cliworker.NodeCLI
}

type loginAPI interface {
	StartLogin(user int64, cli cliworker.CLI, slot cliworker.Slot) (cliworker.LoginInfo, error)
	LoginInfo(user int64, cli cliworker.CLI, slot cliworker.Slot) (cliworker.LoginInfo, bool, error)
	SubmitLoginCode(user int64, cli cliworker.CLI, slot cliworker.Slot, code string) error
	CancelLogin(user int64, cli cliworker.CLI, slot cliworker.Slot) error
	Status(ctx context.Context, user int64, cli cliworker.CLI, slot cliworker.Slot) (cliworker.AuthStatus, error)
}

type loginPin struct {
	node    int64
	row     pin
	attempt int64
}

type loginTarget struct {
	api  loginAPI
	node int64
	seen loginPin
}

type nodeLogins struct {
	s    *Service
	node int64
}

func (s *Service) targetFor(node int64) loginTarget {
	if node == 0 {
		return loginTarget{api: s.worker}
	}
	return loginTarget{api: nodeLogins{s, node}, node: node}
}

func (s *Service) loginTarget(ctx context.Context, user int64, a ref) (loginTarget, error) {
	unlock := s.lockAccount(watchKey{user, a})
	defer unlock()
	known, found, err := s.load(ctx, user, a)
	if err != nil {
		return loginTarget{}, err
	}
	seen := s.pinOf(watchKey{user, a})
	node := known.node
	switch {
	case !found:
		node = seen.node
	case seen.attempt == 0 || seen.node != known.node || seen.row != known.pin():
		seen = loginPin{node: known.node, row: known.pin()}
	}
	t := s.targetFor(node)
	t.seen = seen
	return t, nil
}

func (s *Service) pinOf(key watchKey) loginPin {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.logins[key]
}

func (s *Service) placement(ctx context.Context, user int64, a ref) (row, bool, bool, error) {
	key := watchKey{user, a}
	unlock := s.lockAccount(key)
	defer unlock()
	known, found, err := s.load(ctx, user, a)
	if err != nil || found {
		return known, found, false, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, attempt := s.logins[key]
	delete(s.logins, key)
	return known, false, attempt, nil
}

const liveNodeFrom = `FROM nodes n JOIN users u ON u.id = n.user_id AND u.cli_identity = n.identity
	WHERE n.id = ? AND n.user_id = ? AND n.confirmed_at IS NOT NULL AND n.removed_at IS NULL
	AND EXISTS (SELECT 1 FROM node_workspaces w WHERE w.node_id = n.id AND w.user_id = n.user_id)`

func (n nodeLogins) remote(ctx context.Context, user int64) (*cliworker.Remote, cliowner.Account, error) {
	link, ok := n.s.nodes.(NodeLink)
	if !ok {
		return nil, cliowner.Account{}, ErrNodeOffline
	}
	identity, err := liveNodeIdentity(ctx, n.s.db, user, n.node)
	if err != nil {
		return nil, cliowner.Account{}, err
	}
	remote, err := link.Remote(user, n.node)
	if err != nil || remote == nil {
		return nil, cliowner.Account{}, ErrNodeOffline
	}
	return remote, cliowner.Account{User: user, Identity: identity}, nil
}

func offline(err error) error {
	if errors.Is(err, cliworker.ErrUnreachable) {
		return ErrNodeOffline
	}
	return err
}

func (n nodeLogins) call(user int64, f func(ctx context.Context, r *cliworker.Remote, a cliowner.Account) error) error {
	ctx := context.Background()
	remote, acct, err := n.remote(ctx, user)
	if err != nil {
		return err
	}
	return offline(f(ctx, remote, acct))
}

func (n nodeLogins) StartLogin(user int64, cli cliworker.CLI, slot cliworker.Slot) (info cliworker.LoginInfo, err error) {
	err = n.call(user, func(ctx context.Context, r *cliworker.Remote, a cliowner.Account) (err error) {
		info, err = r.NodeStartLogin(ctx, a, cli, slot)
		return err
	})
	return info, err
}

func (n nodeLogins) LoginInfo(user int64, cli cliworker.CLI, slot cliworker.Slot) (info cliworker.LoginInfo, ok bool, err error) {
	err = n.call(user, func(ctx context.Context, r *cliworker.Remote, a cliowner.Account) (err error) {
		info, err = r.NodeLogin(ctx, a, cli, slot)
		return err
	})
	if errors.Is(err, cliworker.ErrNoLogin) || errors.Is(err, cliworker.ErrUnknownAccount) || errors.Is(err, cliworker.ErrNotFound) {
		return cliworker.LoginInfo{}, false, nil
	}
	return info, err == nil, err
}

func (n nodeLogins) SubmitLoginCode(user int64, cli cliworker.CLI, slot cliworker.Slot, code string) error {
	return n.call(user, func(ctx context.Context, r *cliworker.Remote, a cliowner.Account) error {
		return r.NodeSubmitLoginCode(ctx, a, cli, slot, code)
	})
}

func (n nodeLogins) CancelLogin(user int64, cli cliworker.CLI, slot cliworker.Slot) error {
	return n.call(user, func(ctx context.Context, r *cliworker.Remote, a cliowner.Account) error {
		return r.NodeCancelLogin(ctx, a, cli, slot)
	})
}

func (n nodeLogins) Status(_ context.Context, user int64, cli cliworker.CLI, slot cliworker.Slot) (st cliworker.AuthStatus, err error) {
	err = n.call(user, func(ctx context.Context, r *cliworker.Remote, a cliowner.Account) (err error) {
		st, err = r.NodeStatus(ctx, a, cli, slot)
		return err
	})
	return st, err
}

func (n nodeLogins) available(ctx context.Context, user int64, cli cliworker.CLI) (bool, error) {
	remote, _, err := n.remote(ctx, user)
	if err != nil {
		return false, err
	}
	n.s.mu.Lock()
	cached, ok := n.s.health[n.node]
	n.s.mu.Unlock()
	if ok && n.s.clock().Sub(cached.at) < healthTTL {
		return cached.clis[cli].Found, nil
	}
	h, err := remote.NodeHealth(ctx)
	if err != nil {
		return false, offline(err)
	}
	n.s.mu.Lock()
	n.s.health[n.node] = healthEntry{at: n.s.clock(), clis: h.CLIs}
	n.s.mu.Unlock()
	return h.CLIs[cli].Found, nil
}

type rowQuerier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func liveNodeIdentity(ctx context.Context, q rowQuerier, user, node int64) (string, error) {
	var identity string
	err := q.QueryRowContext(ctx, `SELECT u.cli_identity `+liveNodeFrom, node, user).Scan(&identity)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errNoNode
	}
	return identity, err
}

func (s *Service) nodeEnabled(w http.ResponseWriter) bool {
	if s.mode == Off {
		writeError(w, http.StatusConflict, unusableCode(ErrOff), ErrOff.Error())
		return false
	}
	return true
}

func (s *Service) serverChecks(w http.ResponseWriter, r *http.Request, a ref) bool {
	if !s.usable(w, r) {
		return false
	}
	if ok, err := s.cliAvailable(a.cli); err != nil {
		workerError(w, r, a, err)
		return false
	} else if !ok {
		writeError(w, http.StatusServiceUnavailable, apierr.CodeCLINotInstalled, a.cli.Name()+" is not installed on this server",
			apierr.Params{"cli": a.cli.Name()})
		return false
	}
	return true
}

func (s *Service) admit(w http.ResponseWriter, r *http.Request, a ref, node int64) bool {
	if node == 0 {
		return s.serverChecks(w, r, a)
	}
	return s.nodeEnabled(w)
}

func (s *Service) withLogin(h func(w http.ResponseWriter, r *http.Request, user int64, a ref, t loginTarget)) http.HandlerFunc {
	return s.withHandle(func(w http.ResponseWriter, r *http.Request, user int64, a ref) {
		t, err := s.loginTarget(r.Context(), user, a)
		if err != nil {
			serverError(w, r, err)
			return
		}
		if s.admit(w, r, a, t.node) {
			h(w, r, user, a, t)
		}
	})
}

type loginStartRequest struct {
	NodeID nodeChoice `json:"node_id"`
}

func readLoginStart(w http.ResponseWriter, r *http.Request) (loginStartRequest, bool) {
	var req loginStartRequest
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		writeError(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body")
		return req, false
	}
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		return req, true
	}
	if err := cliworker.DecodeStrict(bytes.NewReader(data), maxBody, &req); err != nil || string(data) == "null" {
		writeError(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body")
		return req, false
	}
	return req, true
}

func (s *Service) handleStartLogin(w http.ResponseWriter, r *http.Request, user int64, a ref) {
	req, ok := readLoginStart(w, r)
	if !ok {
		return
	}
	key := watchKey{user, a}
	unlock := s.lockAccount(key)
	defer unlock()
	known, found, err := s.load(r.Context(), user, a)
	if err != nil {
		serverError(w, r, err)
		return
	}
	node := known.node
	if req.NodeID.set {
		want := int64(0)
		if req.NodeID.id != nil {
			want = *req.NodeID.id
			if _, err := liveNodeIdentity(r.Context(), s.db, user, want); err != nil {
				workerError(w, r, a, err)
				return
			}
		}
		if found && want != known.node {
			writeError(w, http.StatusConflict, apierr.CodeCLIAccountElsewhere, "this account runs somewhere else: move it first")
			return
		}
		node = want
	}
	if !s.admit(w, r, a, node) {
		return
	}
	t := s.targetFor(node)
	if node != 0 {
		nl := t.api.(nodeLogins)
		available, err := nl.available(r.Context(), user, a.cli)
		if err != nil {
			workerError(w, r, a, err)
			return
		}
		if !available {
			writeError(w, http.StatusServiceUnavailable, apierr.CodeCLINotOnComputer, a.cli.Name()+" is not installed on your computer",
				apierr.Params{"cli": a.cli.Name()})
			return
		}
	}
	info, err := t.api.StartLogin(user, a.cli, a.slot)
	if err != nil {
		workerError(w, r, a, err)
		return
	}
	s.mu.Lock()
	if node != 0 {
		s.attempts++
		s.logins[key] = loginPin{node: node, row: known.pin(), attempt: s.attempts}
	} else {
		delete(s.logins, key)
	}
	s.mu.Unlock()
	s.watch(user, a)
	writeJSON(w, http.StatusOK, info)
}

func (s *Service) connectOnNode(ctx context.Context, user int64, a ref, seen loginPin, method string) (bool, error) {
	key := watchKey{user, a}
	node, target := seen.node, seen.row
	if node == 0 || (seen.attempt != 0 && s.pinOf(key) != seen) {
		return false, nil
	}
	var res sql.Result
	var err error
	if target == (pin{}) {
		res, err = s.db.ExecContext(ctx, `INSERT INTO cli_accounts (user_id, cli, slot, state, auth_method, node_id)
			SELECT ?, ?, ?, 'connected', ?, ? WHERE EXISTS (SELECT 1 `+liveNodeFrom+`)
			ON CONFLICT (user_id, cli, slot) DO NOTHING`, user, string(a.cli), a.number(), method, node, node, user)
	} else {
		res, err = s.db.ExecContext(ctx, `UPDATE cli_accounts SET state = 'connected',
			auth_method = CASE WHEN ? = '' THEN auth_method ELSE ? END,
			updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
			WHERE id = ? AND generation = ? AND node_id = ? AND EXISTS (SELECT 1 `+liveNodeFrom+`)`,
			method, method, target.account, target.generation, node, node, user)
	}
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n > 0 {
		s.mu.Lock()
		delete(s.logins, key)
		s.mu.Unlock()
		s.notifyChanged()
	}
	return n > 0, nil
}

func (s *Service) settleNode(ctx context.Context, user int64, a ref, info cliworker.LoginInfo, t loginTarget, status bool) error {
	if info.State != cliworker.LoginConnected {
		return nil
	}
	method := ""
	if status {
		if st, err := t.api.Status(ctx, user, a.cli, a.slot); err == nil && st.LoggedIn {
			method = st.Method
		}
	}
	key := watchKey{user, a}
	unlock := s.lockAccount(key)
	defer unlock()
	s.mu.Lock()
	done := s.settled[key].Equal(info.StartedAt)
	s.mu.Unlock()
	if done {
		if method == "" {
			return nil
		}
		_, err := s.db.ExecContext(ctx, `UPDATE cli_accounts SET auth_method = ?, updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
			WHERE user_id = ? AND cli = ? AND slot = ? AND node_id = ? AND state = 'connected' AND auth_method <> ?
			AND EXISTS (SELECT 1 `+liveNodeFrom+`)`,
			method, user, string(a.cli), a.number(), t.node, method, t.node, user)
		return err
	}
	if applied, err := s.connectOnNode(ctx, user, a, t.seen, method); err != nil || !applied {
		return err
	}
	s.mu.Lock()
	s.settled[key] = info.StartedAt
	s.mu.Unlock()
	return nil
}

func (s *Service) computerAccount(ctx context.Context, user int64, a ref, out Account, t loginTarget) (Account, error) {
	nl, node := nodeLogins{s, t.node}, t.node
	out.Available = false
	s.mu.Lock()
	at, recent := s.started[watchKey{user, a}]
	s.mu.Unlock()
	if recent && time.Since(at) < recentLogin {
		if info, ok, err := nl.LoginInfo(user, a.cli, a.slot); err == nil && ok {
			if err := s.settleNode(ctx, user, a, info, t, false); err != nil {
				return Account{}, err
			}
			out.Login = &info
		}
	}
	if r, ok, err := s.load(ctx, user, a); err != nil {
		return Account{}, err
	} else if ok {
		if r.node != node {
			return s.account(ctx, user, a)
		}
		out = r.fill(out)
	}
	out, err := s.nodeView(ctx, user, out, node)
	if err != nil {
		return Account{}, err
	}
	if out.NodeID != nil {
		if available, err := nl.available(ctx, user, a.cli); err == nil {
			out.Available = available
		}
	}
	return out, nil
}

func (s *Service) updateAdmitted(w http.ResponseWriter, r *http.Request, user int64, a ref, req updateRequest) bool {
	known, _, err := s.load(r.Context(), user, a)
	if err != nil {
		serverError(w, r, err)
		return false
	}
	node := known.node
	if req.NodeID.set {
		node = 0
		if req.NodeID.id != nil {
			node = max(*req.NodeID.id, 1)
		}
	}
	return s.admit(w, r, a, node)
}
