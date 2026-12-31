package cliaccounts

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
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
	started time.Time
}

type loginTarget struct {
	api  loginAPI
	node int64
	seen loginPin
}

type nodeLogins struct {
	s       *Service
	node    int64
	started time.Time
}

func (s *Service) targetFor(node int64) loginTarget {
	if node == 0 {
		return loginTarget{api: s.worker}
	}
	return loginTarget{api: nodeLogins{s: s, node: node}, node: node}
}

func (s *Service) placeOf(ctx context.Context, user int64, a ref) (row, int64, error) {
	known, found, err := s.load(ctx, user, a)
	if err != nil || found {
		return known, known.node, err
	}
	return known, s.pinOf(watchKey{user, a}).node, nil
}

func (s *Service) loginTarget(ctx context.Context, user int64, a ref) (loginTarget, error) {
	if _, node, err := s.placeOf(ctx, user, a); err != nil || node == 0 {
		return s.targetFor(0), err
	}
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
	case seen.row != known.pin():
		seen = loginPin{node: known.node, row: known.pin()}
	}
	t := s.targetFor(node)
	t.seen = seen
	if nl, ok := t.api.(nodeLogins); ok {
		nl.started = seen.started
		t.api = nl
	}
	return t, nil
}

func (s *Service) pinOf(key watchKey) loginPin {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.logins[key]
}

const liveNode = `n.confirmed_at IS NOT NULL AND n.removed_at IS NULL AND u.disabled_at IS NULL
	AND NOT EXISTS (SELECT 1 FROM account_deletions d WHERE d.user_id = u.id)
	AND EXISTS (SELECT 1 FROM node_workspaces w WHERE w.node_id = n.id AND w.user_id = n.user_id)`

const nodeJoin = `FROM nodes n JOIN users u ON u.id = n.user_id AND u.cli_identity = n.identity WHERE `

const liveNodeFrom = nodeJoin + `n.id = ? AND n.user_id = ? AND ` + liveNode

const rowOnLiveNode = `(node_id IS NULL OR EXISTS (SELECT 1 ` + nodeJoin + `n.id = cli_accounts.node_id AND n.user_id = cli_accounts.user_id AND ` + liveNode + `))`

func (n nodeLogins) remote(ctx context.Context, user int64) (*cliworker.Remote, cliowner.Account, error) {
	identity, err := liveNodeIdentity(ctx, n.s.db, user, n.node)
	if err != nil {
		return nil, cliowner.Account{}, err
	}
	link, ok := n.s.nodes.(NodeLink)
	if !ok {
		return nil, cliowner.Account{}, ErrNodeOffline
	}
	remote, err := link.Remote(user, n.node)
	if err != nil || remote == nil {
		return nil, cliowner.Account{}, ErrNodeOffline
	}
	return remote, cliowner.Account{User: user, Identity: identity}, nil
}

var errNodeOtherAccount = errors.New("this computer still keeps the pairing of another account")

func offline(err error) error {
	switch {
	case errors.Is(err, cliworker.ErrUnreachable):
		return ErrNodeOffline
	case errors.Is(err, cliworker.ErrUnknownAccount):
		return fmt.Errorf("%w: %w", errNodeOtherAccount, err)
	}
	return err
}

func (n nodeLogins) call(user int64, f func(ctx context.Context, r *cliworker.Remote, a cliowner.Account) error) error {
	return n.callIn(context.Background(), user, f)
}

func (n nodeLogins) callIn(ctx context.Context, user int64, f func(ctx context.Context, r *cliworker.Remote, a cliowner.Account) error) error {
	remote, acct, err := n.remote(ctx, user)
	if err != nil {
		return err
	}
	return offline(f(ctx, remote, acct))
}

func (n nodeLogins) StartLogin(user int64, cli cliworker.CLI, slot cliworker.Slot) (info cliworker.LoginInfo, err error) {
	err = n.call(user, func(ctx context.Context, r *cliworker.Remote, a cliowner.Account) (err error) {
		info, err = r.NodeStartLogin(ctx, a, cli, slot)
		if err == nil {
			info.Reason = reasonFrom(ctx, r, a, info)
		}
		return err
	})
	return info, err
}

func (n nodeLogins) LoginInfo(user int64, cli cliworker.CLI, slot cliworker.Slot) (info cliworker.LoginInfo, ok bool, err error) {
	err = n.call(user, func(ctx context.Context, r *cliworker.Remote, a cliowner.Account) (err error) {
		info, err = r.NodeLogin(ctx, a, cli, slot, cliworker.AttemptOf(n.started))
		if err == nil {
			info.Reason = reasonFrom(ctx, r, a, info)
		}
		return err
	})
	if errors.Is(err, cliworker.ErrNoLogin) || errors.Is(err, cliworker.ErrUnknownAccount) || errors.Is(err, cliworker.ErrNotFound) {
		return cliworker.LoginInfo{}, false, nil
	}
	return info, err == nil, err
}

func endedWithoutSignIn(info *cliworker.LoginInfo) bool {
	return info != nil && (info.State == cliworker.LoginFailed || info.State == cliworker.LoginExpired)
}

func reasonFrom(ctx context.Context, r *cliworker.Remote, a cliowner.Account, info cliworker.LoginInfo) cliworker.LoginReason {
	if !endedWithoutSignIn(&info) {
		return ""
	}
	reason, err := r.NodeLoginReason(ctx, a, info.CLI, info.Slot, cliworker.AttemptOf(info.StartedAt))
	if (err != nil || reason == "") && info.State == cliworker.LoginExpired {
		return cliworker.LoginTimedOut
	}
	return reason
}

func (n nodeLogins) SubmitLoginCode(user int64, cli cliworker.CLI, slot cliworker.Slot, code string) error {
	return n.call(user, func(ctx context.Context, r *cliworker.Remote, a cliowner.Account) error {
		return r.NodeSubmitLoginCode(ctx, a, cli, slot, cliworker.AttemptOf(n.started), code)
	})
}

func (n nodeLogins) CancelLogin(user int64, cli cliworker.CLI, slot cliworker.Slot) error {
	return n.call(user, func(ctx context.Context, r *cliworker.Remote, a cliowner.Account) error {
		return r.NodeCancelLogin(ctx, a, cli, slot, cliworker.AttemptOf(n.started))
	})
}

func (n nodeLogins) Status(_ context.Context, user int64, cli cliworker.CLI, slot cliworker.Slot) (cliworker.AuthStatus, error) {
	return n.statusIn(context.Background(), user, cli, slot)
}

func (n nodeLogins) statusIn(ctx context.Context, user int64, cli cliworker.CLI, slot cliworker.Slot) (st cliworker.AuthStatus, err error) {
	err = n.callIn(ctx, user, func(ctx context.Context, r *cliworker.Remote, a cliowner.Account) (err error) {
		st, err = r.NodeStatus(ctx, a, cli, slot)
		return err
	})
	return st, err
}

func (n nodeLogins) available(ctx context.Context, user int64, cli cliworker.CLI) (bool, error) {
	clis, err := n.installed(ctx, user, false)
	return clis[cli].Found, err
}

func (n nodeLogins) installed(ctx context.Context, user int64, fresh bool) (map[cliworker.CLI]cliworker.NodeCLI, error) {
	remote, _, err := n.remote(ctx, user)
	if err != nil {
		return nil, err
	}
	n.s.mu.Lock()
	cached, ok := n.s.health[n.node]
	n.s.mu.Unlock()
	if ok && !fresh && n.s.clock().Sub(cached.at) < healthTTL {
		return cached.clis, nil
	}
	h, err := remote.NodeHealth(ctx)
	if err != nil {
		return nil, offline(err)
	}
	n.s.mu.Lock()
	n.s.health[n.node] = healthEntry{at: n.s.clock(), clis: h.CLIs}
	n.s.mu.Unlock()
	return h.CLIs, nil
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
		apierr.Write(w, http.StatusConflict, unusableCode(ErrOff), ErrOff.Error())
		return false
	}
	return true
}

func (s *Service) serverUsable(ctx context.Context, cli cliworker.CLI) bool {
	if s.Usable(ctx) != nil {
		return false
	}
	available, err := s.cliAvailable(ctx, cli)
	return err == nil && available
}

func (s *Service) allowed(w http.ResponseWriter, r *http.Request, node int64) bool {
	if node != 0 {
		return s.nodeEnabled(w)
	}
	return s.usable(w, r)
}

func (s *Service) admit(w http.ResponseWriter, r *http.Request, a ref, node int64) bool {
	if !s.allowed(w, r, node) {
		return false
	}
	if node != 0 {
		return true
	}
	if ok, err := s.cliAvailable(r.Context(), a.cli); err != nil {
		workerError(w, r, a, err)
		return false
	} else if !ok {
		apierr.Write(w, http.StatusServiceUnavailable, apierr.CodeCLINotInstalled, a.cli.Name()+" is not installed on this server",
			apierr.Params{"cli": a.cli.Name()})
		return false
	}
	return true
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
		return req, false
	}
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		return req, true
	}
	return req, cliworker.DecodeStrict(bytes.NewReader(data), maxBody, &req) == nil && string(data) != "null"
}

func (s *Service) handleStartLogin(w http.ResponseWriter, r *http.Request, user int64, a ref) {
	var req loginStartRequest
	valid, read := true, false
	if !a.cli.OnComputer() {
		req, valid = readLoginStart(w, r)
		read = true
		if valid && req.NodeID.id != nil {
			writeServerOnly(w, a)
			return
		}
	}
	first, found, err := s.load(r.Context(), user, a)
	if err != nil {
		serverError(w, r, err)
		return
	}
	admitted := first.node
	if found && !s.admit(w, r, a, first.node) {
		return
	}
	if !read {
		req, valid = readLoginStart(w, r)
	}
	dest := first.node
	if valid && req.NodeID.set {
		dest = req.NodeID.place()
	}
	if !found {
		if !s.admit(w, r, a, dest) {
			return
		}
		admitted = dest
	}
	if !valid {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body")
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
			apierr.Write(w, http.StatusConflict, apierr.CodeCLIAccountElsewhere, "this account runs somewhere else: move it first")
			return
		}
		node = want
	}
	if node != admitted && !s.admit(w, r, a, node) {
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
			apierr.Write(w, http.StatusServiceUnavailable, apierr.CodeCLINotOnComputer, a.cli.Name()+" is not installed on your computer",
				apierr.Params{"cli": a.cli.Name()})
			return
		}
	}
	info, err := t.api.StartLogin(user, a.cli, a.slot)
	if err != nil {
		workerError(w, r, a, err)
		return
	}
	attempt := int64(0)
	s.mu.Lock()
	if node != 0 {
		s.attempts++
		attempt = s.attempts
		s.logins[key] = loginPin{node: node, row: known.pin(), attempt: attempt, started: info.StartedAt}
	} else {
		delete(s.logins, key)
	}
	s.mu.Unlock()
	s.watch(user, a, attempt)
	started := personalEvent(audit.CLIAccountSignInStarted, user, a)
	started.Details["node"] = node != 0
	if err := audit.Record(context.WithoutCancel(r.Context()), s.db, started); err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Service) connectOnNode(ctx context.Context, user int64, a ref, seen loginPin, method string) (bool, error) {
	key := watchKey{user, a}
	node, target := seen.node, seen.row
	if node == 0 || s.pinOf(key).attempt != seen.attempt {
		return false, nil
	}
	n, err := int64(0), error(nil)
	if target == (pin{}) {
		n, err = s.insertOnNode(ctx, user, a, node, method)
	} else {
		n, err = s.reconnectOnNode(ctx, user, target, node, method)
	}
	if err != nil {
		return false, err
	}
	if n > 0 {
		s.connectedOnNode(key)
	}
	return n > 0, nil
}

func (s *Service) reconnectOnNode(ctx context.Context, user int64, target pin, node int64, method string) (int64, error) {
	res, err := s.db.ExecContext(ctx, `UPDATE cli_accounts SET state = 'connected', limits=NULL, limits_at=NULL, wait_login=wait_login+1,
		auth_method = CASE WHEN ? = '' THEN auth_method ELSE ? END,
		updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
		WHERE generation = ? AND EXISTS (SELECT 1 `+liveNodeFrom+`)`,
		method, method, target.generation, node, user)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *Service) handleNodeCheck(w http.ResponseWriter, r *http.Request, user int64, a ref) {
	_, placed, err := s.load(r.Context(), user, a)
	if err != nil {
		serverError(w, r, err)
		return
	}
	var req loginStartRequest
	if !placed {
		valid := false
		if req, valid = readLoginStart(w, r); !valid {
			apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body")
			return
		}
	}
	t, err := s.loginTarget(r.Context(), user, a)
	if err != nil {
		serverError(w, r, err)
		return
	}
	if !placed && req.NodeID.set {
		if req.NodeID.id != nil && !a.cli.OnComputer() {
			writeServerOnly(w, a)
			return
		}
		t = s.targetFor(req.NodeID.place())
	}
	if !s.admit(w, r, a, t.node) {
		return
	}
	if placed || (t.node == 0 && s.mode != Local) {
		s.handleCheck(w, r, user, a, t)
		return
	}
	s.handleFirstCheck(w, r, user, a, t)
}

func (s *Service) handleFirstCheck(w http.ResponseWriter, r *http.Request, user int64, a ref, t loginTarget) {
	signedIn, err := s.checkFirst(r.Context(), user, a, t)
	if err != nil {
		workerError(w, r, a, err)
		return
	}
	if !signedIn && t.node != 0 {
		acct, err := s.computerAccount(r.Context(), user, a, unsavedAccount(a), t)
		if err != nil {
			serverError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, acct)
		return
	}
	s.writeAccount(w, r, user, a)
}

func (s *Service) checkFirst(ctx context.Context, user int64, a ref, t loginTarget) (bool, error) {
	before := s.pinOf(watchKey{user, a})
	st, err := t.api.Status(ctx, user, a.cli, a.slot)
	if err != nil || !st.LoggedIn {
		return false, err
	}
	return true, s.saveFirst(ctx, user, a, before, t.node, st.Method)
}

func unsavedAccount(a ref) Account {
	return Account{ID: a.handle(), CLI: a.cli, Slot: a.number(), Name: a.cli.Name(), State: Disconnected, Limits: []cliworker.Limit{}}
}

func (s *Service) saveFirst(ctx context.Context, user int64, a ref, before loginPin, node int64, method string) error {
	key := watchKey{user, a}
	unlock := s.lockAccount(key)
	defer unlock()
	if s.pinOf(key) != before {
		return nil
	}
	if node == 0 {
		return s.setConnected(ctx, user, a, method)
	}
	n, err := s.insertOnNode(ctx, user, a, node, method)
	if err != nil || n == 0 {
		return err
	}
	s.connectedOnNode(key)
	return nil
}

func (s *Service) insertOnNode(ctx context.Context, user int64, a ref, node int64, method string) (int64, error) {
	res, err := s.db.ExecContext(ctx, `INSERT INTO cli_accounts (user_id, cli, slot, state, auth_method, node_id)
		SELECT ?, ?, ?, 'connected', ?, ? WHERE EXISTS (SELECT 1 `+liveNodeFrom+`)
		ON CONFLICT (user_id, cli, slot) DO NOTHING`, user, string(a.cli), a.number(), method, node, node, user)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (s *Service) connectedOnNode(key watchKey) {
	s.invalidateLimits(key)
	s.mu.Lock()
	delete(s.logins, key)
	s.mu.Unlock()
	s.notifyChanged()
}

func (s *Service) settleNode(ctx context.Context, user int64, a ref, info cliworker.LoginInfo, t loginTarget) error {
	if info.State != cliworker.LoginConnected || (t.seen.attempt != 0 && !info.StartedAt.Equal(t.seen.started)) {
		return nil
	}
	method := ""
	if st, err := t.api.Status(ctx, user, a.cli, a.slot); err == nil && st.LoggedIn {
		method = st.Method
	}
	key := watchKey{user, a}
	unlock := s.lockAccount(key)
	defer unlock()
	s.mu.Lock()
	done := s.settled[key].Equal(info.StartedAt)
	s.mu.Unlock()
	if done {
		return nil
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
	nl, node := nodeLogins{s: s, node: t.node, started: t.seen.started}, t.node
	out.Available = false
	s.mu.Lock()
	at, recent := s.started[watchKey{user, a}]
	s.mu.Unlock()
	if recent && time.Since(at) < recentLogin && t.seen.attempt != 0 {
		if info, ok, err := nl.LoginInfo(user, a.cli, a.slot); err == nil && ok {
			out.Login = &info
		}
	}
	r, ok, err := s.load(ctx, user, a)
	if err != nil {
		return Account{}, err
	}
	if r.pin() != t.seen.row {
		return s.account(ctx, user, a)
	}
	if ok {
		out = r.fill(out)
	}
	if out.State == Connected && endedWithoutSignIn(out.Login) {
		out.Login = nil
	}
	out, err = s.nodeView(ctx, user, out, node)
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
