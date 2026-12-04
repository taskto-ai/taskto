package cliaccounts

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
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
	const base = "/api/me/cli-accounts"
	mux.Handle("GET "+base, me(s.handleList))
	mux.Handle("POST "+base+"/{account}/login", me(s.withAccount(s.onServer(s.handleStartLogin))))
	mux.Handle("GET "+base+"/{account}/login", me(s.withAccount(s.onServer(s.handleLogin))))
	mux.Handle("POST "+base+"/{account}/login/code", me(s.withAccount(s.onServer(s.handleCode))))
	mux.Handle("DELETE "+base+"/{account}/login", me(s.withAccount(s.handleCancel)))
	mux.Handle("POST "+base+"/{account}/check", me(s.withAnyAccount(s.onServer(s.handleCheck), s.handleOpenCodeCheck)))
	mux.Handle("POST "+base+"/{account}/key", me(s.withOpenCode(s.handleOpenCodeKey)))
	mux.Handle("PATCH "+base+"/{account}", me(s.withAccount(s.handleUpdate)))
	mux.Handle("DELETE "+base+"/{account}", me(s.withPlacedAccount(s.withAnyAccount(s.handleDisconnect, s.handleOpenCodeDisconnect))))
}

func caller(r *http.Request) int64 {
	u, _ := auth.UserFrom(r.Context())
	return u.ID
}

type accountHandler func(w http.ResponseWriter, r *http.Request, user int64, a ref)

func (s *Service) withAccount(h accountHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		a, ok := parseHandle(r.PathValue("account"))
		if !ok {
			writeError(w, http.StatusNotFound, apierr.CodeNotFound, "unknown CLI account: it is a CLI (claude, codex, grok), or one followed by -2 to -9")
			return
		}
		if !s.usable(w, r) {
			return
		}
		if ok, err := s.cliAvailable(a.cli); err != nil {
			workerError(w, r, a, err)
			return
		} else if !ok {
			writeError(w, http.StatusServiceUnavailable, apierr.CodeCLINotInstalled, a.cli.Name()+" is not installed on this server",
				apierr.Params{"cli": a.cli.Name()})
			return
		}
		h(w, r, caller(r), a)
	}
}

func (s *Service) withPlacedAccount(otherwise http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		a, ok := parseHandle(r.PathValue("account"))
		if !ok {
			otherwise(w, r)
			return
		}
		if !s.usable(w, r) {
			return
		}
		known, found, err := s.load(r.Context(), caller(r), a)
		if err != nil {
			serverError(w, r, err)
			return
		}
		if found && known.node != 0 {
			removed, err := s.removePlaced(context.WithoutCancel(r.Context()), caller(r), a, known)
			if err != nil {
				serverError(w, r, err)
				return
			}
			if removed {
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		otherwise(w, r)
	}
}

func (s *Service) removePlaced(ctx context.Context, user int64, a ref, known row) (bool, error) {
	unlock := s.lockAccount(watchKey{user, a})
	defer unlock()
	res, err := s.db.ExecContext(ctx, `DELETE FROM cli_accounts WHERE id = ? AND generation = ?`, known.id, known.generation)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n > 0, err
}

func (s *Service) onServer(h accountHandler) accountHandler {
	return func(w http.ResponseWriter, r *http.Request, user int64, a ref) {
		known, ok, err := s.load(r.Context(), user, a)
		if err != nil {
			serverError(w, r, err)
			return
		}
		if ok && known.node != 0 {
			writeError(w, http.StatusConflict, apierr.CodeCLIAccountOnComputer, "this account runs on your computer: this server doesn't sign it in")
			return
		}
		h(w, r, user, a)
	}
}

func (s *Service) usable(w http.ResponseWriter, r *http.Request) bool {
	err := s.Usable(r.Context())
	switch {
	case err == nil:
		return true
	case errors.Is(err, ErrOff), errors.Is(err, ErrNoBoundary):
		writeError(w, http.StatusConflict, unusableCode(err), err.Error())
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
	for _, cli := range cliworker.CLIs {
		shown[ref{cli: cli}] = true
	}
	for _, r := range rows {
		shown[r.ref] = true
	}
	s.mu.Lock()
	for k, at := range s.started {
		if k.user == user && time.Since(at) < recentLogin {
			shown[k.ref] = true
		}
	}
	s.mu.Unlock()
	var out []ref
	for _, cli := range cliworker.CLIs {
		for n := 1; n <= maxSlot; n++ {
			if a := refOf(cli, n); shown[a] {
				out = append(out, a)
			}
		}
	}
	return s.withOpenCodeRefs(ctx, user, out)
}

func (s *Service) handleStartLogin(w http.ResponseWriter, r *http.Request, user int64, a ref) {
	unlock := s.lockAccount(watchKey{user, a})
	defer unlock()
	if known, ok, err := s.load(r.Context(), user, a); err != nil {
		serverError(w, r, err)
		return
	} else if ok && known.node != 0 {
		writeError(w, http.StatusConflict, apierr.CodeCLIAccountOnComputer, "this account runs on your computer: this server doesn't sign it in")
		return
	}
	info, err := s.worker.StartLogin(user, a.cli, a.slot)
	if err != nil {
		workerError(w, r, a, err)
		return
	}
	s.watch(user, a)
	slog.InfoContext(r.Context(), "cli login started", "user", user, "account", a.handle())
	writeJSON(w, http.StatusOK, info)
}

func (s *Service) handleLogin(w http.ResponseWriter, r *http.Request, user int64, a ref) {
	info, ok, err := s.worker.LoginInfo(user, a.cli, a.slot)
	if err != nil {
		workerError(w, r, a, err)
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, apierr.CodeCLINoLogin, cliworker.ErrNoLogin.Error())
		return
	}
	if err := s.settle(r.Context(), user, info, false); err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

func (s *Service) handleCode(w http.ResponseWriter, r *http.Request, user int64, a ref) {
	var req struct {
		Code string `json:"code"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if err := s.worker.SubmitLoginCode(user, a.cli, a.slot, req.Code); err != nil {
		workerError(w, r, a, err)
		return
	}
	info, ok, err := s.worker.LoginInfo(user, a.cli, a.slot)
	if err != nil {
		workerError(w, r, a, err)
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, apierr.CodeCLINoLogin, cliworker.ErrNoLogin.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, info)
}

func (s *Service) handleCancel(w http.ResponseWriter, r *http.Request, user int64, a ref) {
	if err := s.worker.CancelLogin(user, a.cli, a.slot); err != nil {
		workerError(w, r, a, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleCheck(w http.ResponseWriter, r *http.Request, user int64, a ref) {
	known, placed, err := s.load(r.Context(), user, a)
	if err != nil {
		serverError(w, r, err)
		return
	}
	st, err := s.worker.Status(r.Context(), user, a.cli, a.slot)
	if err != nil {
		workerError(w, r, a, err)
		return
	}
	unlock := s.lockAccount(watchKey{user, a})
	switch {
	case !placed:
	case st.LoggedIn:
		err = s.setConnectedIfKnown(r.Context(), known.pin(), st.Method)
	default:
		err = s.setReconnect(r.Context(), known.pin())
	}
	unlock()
	if err != nil {
		serverError(w, r, err)
		return
	}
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

type updateRequest struct {
	Label  *string    `json:"label"`
	NodeID nodeChoice `json:"node_id"`
}

var errNoNode = errors.New("no such computer")

func (s *Service) handleUpdate(w http.ResponseWriter, r *http.Request, user int64, a ref) {
	var req updateRequest
	if err := cliworker.DecodeStrict(r.Body, maxBody, &req); err != nil {
		writeError(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body")
		return
	}
	if req.Label == nil && !req.NodeID.set {
		writeError(w, http.StatusBadRequest, apierr.CodeBadRequest, "nothing to change: label and node_id are the fields")
		return
	}
	label := ""
	if req.Label != nil {
		label = strings.TrimSpace(*req.Label)
		if utf8.RuneCountInString(label) > maxLabel || strings.IndexFunc(label, unicode.IsControl) >= 0 {
			writeError(w, http.StatusBadRequest, apierr.CodeCLILabelInvalid, "label: up to 40 characters, on one line", apierr.Params{"max": maxLabel})
			return
		}
	}
	moved, err := s.update(r.Context(), user, a, req, label)
	switch {
	case errors.Is(err, errNoNode):
		writeError(w, http.StatusNotFound, apierr.CodeNotFound, "no such computer")
		return
	case errors.Is(err, sql.ErrNoRows):
		writeError(w, http.StatusNotFound, apierr.CodeCLIAccountNotConnected, "this account isn't connected: connect it first")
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
	return s.nodeView(ctx, user, r.fill(out), r.node)
}

func (s *Service) update(ctx context.Context, user int64, a ref, req updateRequest, label string) (bool, error) {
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
	moved := false
	if req.NodeID.set {
		target := int64(0)
		if req.NodeID.id != nil {
			target = *req.NodeID.id
			if err := ownsLiveNode(ctx, tx, user, target); err != nil {
				return false, err
			}
		}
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
	if moved {
		info, ok, _ := s.worker.LoginInfo(user, a.cli, a.slot)
		s.forget(watchKey{user, a}, info, ok)
	}
	return moved, nil
}

func ownsLiveNode(ctx context.Context, tx *sql.Tx, user, node int64) error {
	var ok int
	err := tx.QueryRowContext(ctx, `SELECT 1 FROM nodes n JOIN users u ON u.id = n.user_id AND u.cli_identity = n.identity
		WHERE n.id = ? AND n.user_id = ? AND n.confirmed_at IS NOT NULL AND n.removed_at IS NULL
		AND EXISTS (SELECT 1 FROM node_workspaces w WHERE w.node_id = n.id AND w.user_id = n.user_id)`, node, user).Scan(&ok)
	if errors.Is(err, sql.ErrNoRows) {
		return errNoNode
	}
	return err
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
	if placed {
		_, err = s.db.ExecContext(ctx, `DELETE FROM cli_accounts WHERE id = ? AND generation = ?`, known.id, known.generation)
	} else {
		_, err = s.db.ExecContext(ctx, `DELETE FROM cli_accounts WHERE user_id = ? AND cli = ? AND slot = ? AND node_id IS NULL`, user, string(a.cli), a.number())
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	slog.InfoContext(r.Context(), "cli account disconnected", "user", user, "account", a.handle())
	w.WriteHeader(http.StatusNoContent)
}

func workerError(w http.ResponseWriter, r *http.Request, a ref, err error) {
	switch {
	case errors.Is(err, ErrNodeOffline):
		writeError(w, http.StatusServiceUnavailable, apierr.CodeCLINodeOffline, err.Error())
	case errors.Is(err, cliworker.ErrNoLogin):
		writeError(w, http.StatusNotFound, apierr.CodeCLINoLogin, err.Error())
	case errors.Is(err, cliworker.ErrBadCode):
		writeError(w, http.StatusBadRequest, apierr.CodeCLILoginCodeInvalid, err.Error(), apierr.Params{"max": maxLoginCode})
	case errors.Is(err, cliworker.ErrNoCodeNeeded):
		writeError(w, http.StatusConflict, apierr.CodeCLILoginNoCode, err.Error())
	case errors.Is(err, cliworker.ErrUnavailable):
		writeError(w, http.StatusServiceUnavailable, apierr.CodeCLINotInstalled, err.Error(), apierr.Params{"cli": a.cli.Name()})
	case errors.Is(err, cliworker.ErrClosed):
		writeError(w, http.StatusServiceUnavailable, apierr.CodeCLIWorkerClosing, err.Error())
	case outage(err):
		writeError(w, http.StatusServiceUnavailable, apierr.CodeCLIWorkerNotReady, ErrNotReady.Error())
	case errors.Is(err, cliworker.ErrForgotten):
		writeError(w, http.StatusGone, apierr.CodeCLIAccountForgotten, err.Error())
	case errors.Is(err, cliworker.ErrRemoving):
		writeError(w, http.StatusConflict, apierr.CodeCLIAccountRemoving, err.Error())
	case errors.Is(err, cliworker.ErrBusy):
		writeError(w, http.StatusConflict, apierr.CodeCLIAccountBusy, err.Error())
	case errors.Is(err, cliworker.ErrOpenCodeImportUnconfirmed):
		writeError(w, http.StatusBadGateway, apierr.CodeCLIOpenCodeUnconfirmed, "OpenCode's acknowledgement of the key could not be confirmed")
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

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	return readJSONLimit(w, r, v, maxBody)
}

func readJSONLimit(w http.ResponseWriter, r *http.Request, v any, limit int64) bool {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, limit))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body")
		return false
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body: one object expected")
		return false
	}
	return true
}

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

func writeError(w http.ResponseWriter, status int, code apierr.Code, msg string, params ...apierr.Params) {
	apierr.Write(w, status, code, msg, params...)
}
