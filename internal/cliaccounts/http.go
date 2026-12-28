package cliaccounts

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/cliworker"
)

func (s *Service) Routes(mux *http.ServeMux, a *auth.Service) {
	me := func(h http.HandlerFunc) http.Handler { return a.RequireUser(h) }
	s.terminalRoutes(mux, a)
	const base = "/api/me/cli-accounts"
	mux.Handle("GET "+base, me(s.handleList))
	mux.Handle("POST "+base+"/{account}/login", me(s.withHandle(s.handleStartLogin)))
	mux.Handle("GET "+base+"/{account}/login", me(s.withLogin(s.handleLogin)))
	mux.Handle("POST "+base+"/{account}/login/code", me(s.withLogin(s.handleCode)))
	mux.Handle("DELETE "+base+"/{account}/login", me(s.withLogin(s.handleCancel)))
	mux.Handle("POST "+base+"/{account}/check", me(s.ifOpenCode(s.withOpenCode(s.handleOpenCodeCheck), s.withHandle(s.handleNodeCheck))))
	mux.Handle("POST "+base+"/{account}/key", me(s.withOpenCode(s.handleOpenCodeKey)))
	mux.Handle("PATCH "+base+"/{account}", me(s.withHandle(s.handleUpdate)))
	mux.Handle("DELETE "+base+"/{account}", me(s.withPlacedAccount(s.withAnyAccount(s.handleDisconnect, s.handleOpenCodeDisconnect))))
}

func caller(r *http.Request) int64 {
	u, _ := auth.UserFrom(r.Context())
	return u.ID
}

type accountHandler func(w http.ResponseWriter, r *http.Request, user int64, a ref)

func (s *Service) withHandle(h accountHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		a, ok := parseHandle(r.PathValue("account"))
		if !ok {
			apierr.Write(w, http.StatusNotFound, apierr.CodeNotFound, "unknown CLI account: it is a CLI (claude, codex, grok, antigravity), or one followed by -2 to -9")
			return
		}
		if s.containerOnly(a.cli) {
			apierr.Write(w, http.StatusConflict, apierr.CodeCLIContainerOnly, a.cli.Name()+" runs only in the CLI worker container, where every person is a Unix user of their own",
				apierr.Params{"cli": a.cli.Name()})
			return
		}
		if a.cli == cliworker.Antigravity && a.slot != "" {
			apierr.Write(w, http.StatusConflict, apierr.CodeCLIOneAccount, a.cli.Name()+" allows one account per person",
				apierr.Params{"cli": a.cli.Name()})
			return
		}
		h(w, r, caller(r), a)
	}
}

func (s *Service) withAccount(h accountHandler) http.HandlerFunc {
	return s.withHandle(func(w http.ResponseWriter, r *http.Request, user int64, a ref) {
		if s.admit(w, r, a, 0) {
			h(w, r, user, a)
		}
	})
}

func (s *Service) withPlacedAccount(otherwise http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		a, ok := parseHandle(r.PathValue("account"))
		if !ok {
			otherwise(w, r)
			return
		}
		known, node, err := s.placeOf(r.Context(), caller(r), a)
		if err != nil {
			serverError(w, r, err)
			return
		}
		if node == 0 {
			otherwise(w, r)
			return
		}
		if !s.nodeEnabled(w) {
			return
		}
		removed, err := s.removePlaced(context.WithoutCancel(r.Context()), caller(r), a, known)
		if err != nil {
			serverError(w, r, err)
			return
		}
		if removed {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		otherwise(w, r)
	}
}

func (s *Service) removePlaced(ctx context.Context, user int64, a ref, known row) (bool, error) {
	key := watchKey{user, a}
	unlock := s.lockAccount(key)
	defer unlock()
	s.mu.Lock()
	if known.id == 0 || s.logins[key].row == known.pin() {
		delete(s.logins, key)
	}
	s.mu.Unlock()
	query, args := `DELETE FROM cli_accounts WHERE id = ? AND generation = ? AND node_id IS NOT NULL`, []any{known.id, known.generation}
	if known.id == 0 {
		query, args = `DELETE FROM cli_accounts WHERE user_id = ? AND cli = ? AND slot = ? AND node_id IS NOT NULL`, []any{user, string(a.cli), a.number()}
	}
	res, err := s.db.ExecContext(ctx, query, args...)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0 || known.id == 0, err
}

func (s *Service) usable(w http.ResponseWriter, r *http.Request) bool {
	err := s.Usable(r.Context())
	switch {
	case err == nil:
		return true
	case errors.Is(err, ErrOff), errors.Is(err, ErrNoBoundary):
		apierr.Write(w, http.StatusConflict, unusableCode(err), err.Error())
	default:
		serverError(w, r, err)
	}
	return false
}

type list struct {
	Enabled    bool        `json:"enabled"`
	Mode       string      `json:"mode"`
	Reason     string      `json:"reason,omitempty"`
	ReasonCode apierr.Code `json:"reason_code,omitempty"`
	Accounts   []Account   `json:"accounts"`
}

func (s *Service) handleList(w http.ResponseWriter, r *http.Request) {
	out := list{Mode: string(s.mode), Accounts: []Account{}}
	if s.mode == Off {
		out.Mode = "off"
	}
	switch err := s.Usable(r.Context()); {
	case err == nil:
		out.Enabled = true
	case errors.Is(err, ErrOff), errors.Is(err, ErrNoBoundary):
		out.Reason, out.ReasonCode = err.Error(), unusableCode(err)
	default:
		serverError(w, r, err)
		return
	}
	if s.mode != Off {
		refs, err := s.listed(r.Context(), caller(r))
		if outage(err) {
			workerError(w, r, ref{cli: cliworker.OpenCode}, err)
			return
		}
		if err != nil {
			serverError(w, r, err)
			return
		}
		for _, a := range refs {
			acct, err := s.account(r.Context(), caller(r), a)
			if outage(err) {
				workerError(w, r, a, err)
				return
			}
			if err != nil {
				serverError(w, r, err)
				return
			}
			out.Accounts = append(out.Accounts, acct)
		}
	}
	writeJSON(w, http.StatusOK, out)
}

const recentLogin = 20 * time.Minute

func (s *Service) listed(ctx context.Context, user int64) ([]ref, error) {
	rows, err := s.own(ctx, user, "")
	if err != nil {
		return nil, err
	}
	shown := map[ref]bool{}
	for _, cli := range s.listedCLIs() {
		shown[ref{cli: cli}] = true
	}
	for _, r := range rows {
		if !s.containerOnly(r.ref.cli) {
			shown[r.ref] = true
		}
	}
	s.mu.Lock()
	for k, at := range s.started {
		if k.user == user && time.Since(at) < recentLogin {
			shown[k.ref] = true
		}
	}
	s.mu.Unlock()
	var out []ref
	for _, cli := range s.listedCLIs() {
		for n := 1; n <= maxSlot; n++ {
			if a := refOf(cli, n); shown[a] {
				out = append(out, a)
			}
		}
	}
	return s.withOpenCodeRefs(ctx, user, out)
}

func (s *Service) listedCLIs() []cliworker.CLI {
	if s.mode == Container {
		return append(slices.Clone(cliworker.CLIs), cliworker.Antigravity)
	}
	return cliworker.CLIs
}

func (s *Service) handleLogin(w http.ResponseWriter, r *http.Request, user int64, a ref, t loginTarget) {
	info, ok, err := t.api.LoginInfo(user, a.cli, a.slot)
	if err != nil {
		workerError(w, r, a, err)
		return
	}
	if !ok {
		apierr.Write(w, http.StatusNotFound, apierr.CodeCLINoLogin, cliworker.ErrNoLogin.Error())
		return
	}
	if t.node == 0 {
		if err := s.settle(r.Context(), user, info, false); err != nil {
			serverError(w, r, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Service) handleCode(w http.ResponseWriter, r *http.Request, user int64, a ref, t loginTarget) {
	var req struct {
		Code string `json:"code"`
	}
	if !apierr.ReadJSON(w, r, &req, maxBody) {
		return
	}
	if err := t.api.SubmitLoginCode(user, a.cli, a.slot, req.Code); err != nil {
		workerError(w, r, a, err)
		return
	}
	info, ok, err := t.api.LoginInfo(user, a.cli, a.slot)
	if err != nil {
		workerError(w, r, a, err)
		return
	}
	if !ok {
		apierr.Write(w, http.StatusNotFound, apierr.CodeCLINoLogin, cliworker.ErrNoLogin.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, info)
}

func (s *Service) handleCancel(w http.ResponseWriter, r *http.Request, user int64, a ref, t loginTarget) {
	if err := t.api.CancelLogin(user, a.cli, a.slot); err != nil {
		workerError(w, r, a, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleCheck(w http.ResponseWriter, r *http.Request, user int64, a ref, t loginTarget) {
	if err := s.checkSaved(r.Context(), user, a, t); err != nil {
		workerError(w, r, a, err)
		return
	}
	s.writeAccount(w, r, user, a)
}

func (s *Service) checkSaved(ctx context.Context, user int64, a ref, t loginTarget) error {
	key := watchKey{user, a}
	known, placed, err := s.load(ctx, user, a)
	if err != nil {
		return err
	}
	before := s.settledAt(key)
	st, err := t.api.Status(ctx, user, a.cli, a.slot)
	if err != nil {
		return err
	}
	unlock := s.lockAccount(key)
	defer unlock()
	switch {
	case !placed || known.node != t.node || (t.node != 0 && (known.pin() != t.seen.row || !s.settledAt(key).Equal(before))):
	case st.LoggedIn:
		var connected *audit.Event
		if a.cli == cliworker.Antigravity {
			event := personalEvent(audit.CLIAccountConnected, user, a)
			connected = &event
		}
		err = s.setConnectedIfKnown(ctx, known.pin(), t.node, st.Method, connected)
		if err == nil && known.state != Connected {
			s.invalidateLimits(key)
		}
	default:
		err = s.setReconnect(ctx, known.pin())
	}
	return err
}

func (s *Service) writeAccount(w http.ResponseWriter, r *http.Request, user int64, a ref) {
	acct, err := s.account(r.Context(), user, a)
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, acct)
}

const maxLabel = 40

type nodeChoice struct {
	set bool
	id  *int64
}

func (n *nodeChoice) UnmarshalJSON(b []byte) error {
	n.set = true
	if string(b) == "null" {
		return nil
	}
	var id int64
	if err := json.Unmarshal(b, &id); err != nil {
		return err
	}
	n.id = &id
	return nil
}

func (n nodeChoice) place() int64 {
	if n.id == nil {
		return 0
	}
	return max(*n.id, 1)
}

type updateRequest struct {
	Label  *string    `json:"label"`
	NodeID nodeChoice `json:"node_id"`
}

var errNoNode = errors.New("no such computer")

type placeChanged struct{ node int64 }

func (e *placeChanged) Error() string {
	return "the account moved to another place while the request was admitted"
}

func (s *Service) handleUpdate(w http.ResponseWriter, r *http.Request, user int64, a ref) {
	first, _, err := s.load(r.Context(), user, a)
	if err != nil {
		serverError(w, r, err)
		return
	}
	var req updateRequest
	decodeErr := cliworker.DecodeStrict(r.Body, maxBody, &req)
	dest := first.node
	if decodeErr == nil && req.NodeID.set {
		dest = req.NodeID.place()
	}
	if decodeErr == nil && dest != 0 && !a.cli.OnComputer() {
		writeServerOnly(w, a)
		return
	}
	if !s.allowed(w, r, dest) {
		return
	}
	if decodeErr != nil {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body")
		return
	}
	if req.Label == nil && !req.NodeID.set {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "nothing to change: label and node_id are the fields")
		return
	}
	label := ""
	if req.Label != nil {
		label = strings.TrimSpace(*req.Label)
		if utf8.RuneCountInString(label) > maxLabel || strings.IndexFunc(label, unicode.IsControl) >= 0 {
			apierr.Write(w, http.StatusBadRequest, apierr.CodeCLILabelInvalid, "label: up to 40 characters, on one line", apierr.Params{"max": maxLabel})
			return
		}
	}
	var moved bool
	for {
		if !s.admit(w, r, a, dest) {
			return
		}
		moved, err = s.update(r.Context(), user, a, req, label, dest)
		elsewhere := (*placeChanged)(nil)
		if !errors.As(err, &elsewhere) {
			break
		}
		dest = elsewhere.node
	}
	switch {
	case errors.Is(err, errNoNode):
		apierr.Write(w, http.StatusNotFound, apierr.CodeNotFound, "no such computer")
		return
	case errors.Is(err, sql.ErrNoRows):
		apierr.Write(w, http.StatusNotFound, apierr.CodeCLIAccountNotConnected, "this account isn't connected: connect it first")
		return
	case err != nil:
		serverError(w, r, err)
		return
	}
	var acct Account
	if moved {
		acct, err = s.placedAccount(r.Context(), user, a)
	} else {
		acct, err = s.account(r.Context(), user, a)
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, acct)
}

func (s *Service) placedAccount(ctx context.Context, user int64, a ref) (Account, error) {
	out := Account{ID: a.handle(), CLI: a.cli, Slot: a.number(), Name: a.cli.Name(), Available: true, State: Disconnected, Limits: []cliworker.Limit{}}
	r, ok, err := s.load(ctx, user, a)
	if err != nil || !ok {
		return out, err
	}
	if r.node != 0 {
		t, err := s.loginTarget(ctx, user, a)
		if err != nil {
			return Account{}, err
		}
		return s.computerAccount(ctx, user, a, r.fill(out), t)
	}
	return s.nodeView(ctx, user, r.fill(out), r.node)
}

func (s *Service) update(ctx context.Context, user int64, a ref, req updateRequest, label string, admitted int64) (bool, error) {
	unlock := s.lockAccount(watchKey{user, a})
	defer unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	known, err := scanRow(tx.QueryRowContext(ctx, `SELECT `+rowColumns+` FROM cli_accounts WHERE user_id = ? AND cli = ? AND slot = ?`,
		user, string(a.cli), a.number()))
	if err != nil {
		return false, err
	}
	moved, target := false, known.node
	if req.NodeID.set {
		target = 0
		if req.NodeID.id != nil {
			target = *req.NodeID.id
			if _, err := liveNodeIdentity(ctx, tx, user, target); err != nil {
				return false, err
			}
		}
	}
	if target != admitted {
		return false, &placeChanged{target}
	}
	if req.NodeID.set {
		moved = target != known.node
		if moved {
			var node any
			if target != 0 {
				node = target
			}
			if _, err := tx.ExecContext(ctx, `UPDATE cli_accounts SET node_id = ?, state = 'reconnect', auth_method = '', limits = NULL, limits_at = NULL,
				updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now') WHERE id = ? AND generation = ?`, node, known.id, known.generation); err != nil {
				return false, err
			}
			err := audit.Record(ctx, tx, audit.Event{Actor: user, Action: audit.CLIAccountLocationChanged, TargetType: audit.TargetUser, Target: user,
				Details: audit.Details{"cli": string(a.cli), "slot": a.number(), "node": target != 0}})
			if err != nil {
				return false, err
			}
		}
	}
	if req.Label != nil {
		if _, err := tx.ExecContext(ctx, `UPDATE cli_accounts SET label = ?, updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')
			WHERE id = ?`, label, known.id); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	if moved && (target == 0 || known.node == 0 && s.serverUsable(ctx, a.cli)) {
		info, ok, _ := s.worker.LoginInfo(user, a.cli, a.slot)
		s.forget(watchKey{user, a}, info, ok)
	}
	return moved, nil
}

func (s *Service) handleDisconnect(w http.ResponseWriter, r *http.Request, user int64, a ref) {
	ctx := context.WithoutCancel(r.Context())
	known, placed, err := s.load(ctx, user, a)
	if err != nil {
		serverError(w, r, err)
		return
	}
	if placed && known.node != 0 {
		unlock := s.lockAccount(watchKey{user, a})
		defer unlock()
		if _, err := s.db.ExecContext(ctx, `DELETE FROM cli_accounts WHERE id = ? AND generation = ?`, known.id, known.generation); err != nil {
			serverError(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if err := s.worker.Logout(ctx, user, a.cli, a.slot); err != nil {
		workerError(w, r, a, err)
		return
	}
	key := watchKey{user, a}
	unlock := s.lockAccount(key)
	defer unlock()
	info, ok, _ := s.worker.LoginInfo(user, a.cli, a.slot)
	s.forget(key, info, ok)
	s.mu.Lock()
	delete(s.started, key)
	s.mu.Unlock()
	if err = s.deleteRow(ctx, user, a, known, placed); err != nil {
		serverError(w, r, err)
		return
	}
	slog.InfoContext(r.Context(), "cli account disconnected", "user", user, "account", a.handle())
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) deleteRow(ctx context.Context, user int64, a ref, known row, placed bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var res sql.Result
	if placed {
		res, err = tx.ExecContext(ctx, `DELETE FROM cli_accounts WHERE id = ? AND generation = ?`, known.id, known.generation)
	} else {
		res, err = tx.ExecContext(ctx, `DELETE FROM cli_accounts WHERE user_id = ? AND cli = ? AND slot = ? AND node_id IS NULL`, user, string(a.cli), a.number())
	}
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 && a.cli == cliworker.Antigravity {
		if err := audit.Record(ctx, tx, personalEvent(audit.CLIAccountDisconnected, user, a)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func writeServerOnly(w http.ResponseWriter, a ref) {
	apierr.Write(w, http.StatusConflict, apierr.CodeCLIServerOnly, a.cli.Name()+" runs only on this server, never on a paired computer",
		apierr.Params{"cli": a.cli.Name()})
}

func workerError(w http.ResponseWriter, r *http.Request, a ref, err error) {
	switch {
	case errors.Is(err, errNoNode):
		apierr.Write(w, http.StatusNotFound, apierr.CodeNotFound, "no such computer")
	case errors.Is(err, ErrNodeOffline):
		apierr.Write(w, http.StatusServiceUnavailable, apierr.CodeCLINodeOffline, err.Error())
	case errors.Is(err, cliworker.ErrHeld):
		apierr.Write(w, http.StatusConflict, apierr.CodeNodePaused, err.Error())
	case errors.Is(err, cliworker.ErrUnsafeAccount):
		apierr.Write(w, http.StatusConflict, apierr.CodeNodeAccountUnsafe, err.Error())
	case errors.Is(err, cliworker.ErrAsksAlways):
		apierr.Write(w, http.StatusConflict, apierr.CodeNodeAsksAlways, err.Error())
	case errors.Is(err, errNodeOtherAccount):
		apierr.Write(w, http.StatusConflict, apierr.CodeNodeOtherAccount, errNodeOtherAccount.Error())
	case errors.Is(err, cliworker.ErrNodeState):
		apierr.Write(w, http.StatusConflict, apierr.CodeNodeStateDamaged, err.Error())
	case errors.Is(err, cliworker.ErrNoLogin):
		apierr.Write(w, http.StatusNotFound, apierr.CodeCLINoLogin, err.Error())
	case errors.Is(err, cliworker.ErrLoginInProgress):
		apierr.Write(w, http.StatusConflict, apierr.CodeCLILoginInProgress, err.Error())
	case errors.Is(err, cliworker.ErrBadCode):
		apierr.Write(w, http.StatusBadRequest, apierr.CodeCLILoginCodeInvalid, err.Error(), apierr.Params{"max": maxLoginCode})
	case errors.Is(err, cliworker.ErrNoCodeNeeded):
		apierr.Write(w, http.StatusConflict, apierr.CodeCLILoginNoCode, err.Error())
	case errors.Is(err, cliworker.ErrNotOnComputer):
		apierr.Write(w, http.StatusServiceUnavailable, apierr.CodeCLINotOnComputer, a.cli.Name()+" is not installed on your computer", apierr.Params{"cli": a.cli.Name()})
	case errors.Is(err, cliworker.ErrUnavailable):
		apierr.Write(w, http.StatusServiceUnavailable, apierr.CodeCLINotInstalled, err.Error(), apierr.Params{"cli": a.cli.Name()})
	case errors.Is(err, cliworker.ErrClosed):
		apierr.Write(w, http.StatusServiceUnavailable, apierr.CodeCLIWorkerClosing, err.Error())
	case outage(err):
		apierr.Write(w, http.StatusServiceUnavailable, apierr.CodeCLIWorkerNotReady, ErrNotReady.Error())
	case errors.Is(err, cliworker.ErrForgotten):
		apierr.Write(w, http.StatusGone, apierr.CodeCLIAccountForgotten, err.Error())
	case errors.Is(err, cliworker.ErrRemoving):
		apierr.Write(w, http.StatusConflict, apierr.CodeCLIAccountRemoving, err.Error())
	case errors.Is(err, cliworker.ErrBusy):
		apierr.Write(w, http.StatusConflict, apierr.CodeCLIAccountBusy, err.Error())
	case errors.Is(err, cliworker.ErrOpenCodeImportUnconfirmed):
		apierr.Write(w, http.StatusBadGateway, apierr.CodeCLIOpenCodeUnconfirmed, "OpenCode's acknowledgement of the key could not be confirmed")
	default:
		serverError(w, r, err)
	}
}

const maxLoginCode = 512

func unusableCode(err error) apierr.Code {
	if errors.Is(err, ErrNoBoundary) {
		return apierr.CodeCLIWorkersNoBoundary
	}
	return apierr.CodeCLIWorkersOff
}

const maxBody = 4 << 10

func serverError(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() != nil {
		return
	}
	slog.ErrorContext(r.Context(), "cliaccounts: request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	apierr.Internal(w)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		slog.Error("cliaccounts: encode response", "err", err)
		status, body = http.StatusInternalServerError, []byte(`{"error":"could not encode the response"}`)
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_, _ = w.Write(append(body, '\n'))
}
