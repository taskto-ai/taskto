package cliaccounts

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
)

type OpenCodeWorker interface {
	OpenCodeInstalled() (bool, error)
	OpenCodeStatus(ctx context.Context, a cliowner.Account, slot cliworker.Slot) (cliworker.AuthStatus, error)
	ImportOpenCodeKey(ctx context.Context, a cliowner.Account, slot cliworker.Slot, key string) error
	RemoveOpenCodeSlot(ctx context.Context, a cliowner.Account, slot cliworker.Slot) (bool, error)
}

const (
	openCodeMethod     = "api_key"
	openCodeFreeMethod = "free"
	maxOpenCodeKey     = 4096
	maxKeyBody         = 16 << 10
)

func (a accountWorker) openCode() (OpenCodeWorker, bool) {
	w, ok := a.w.(OpenCodeWorker)
	return w, ok
}

func (a accountWorker) openCodeInstalled() (bool, error) {
	w, ok := a.openCode()
	if !ok {
		return false, nil
	}
	return w.OpenCodeInstalled()
}

func (a accountWorker) openCodeStatus(ctx context.Context, user int64, slot cliworker.Slot) (cliworker.AuthStatus, error) {
	w, ok := a.openCode()
	if !ok {
		return cliworker.AuthStatus{}, cliworker.ErrUnavailable
	}
	acct, err := a.s.Account(ctx, user)
	if err != nil {
		return cliworker.AuthStatus{}, err
	}
	return w.OpenCodeStatus(ctx, acct, slot)
}

func (a accountWorker) importOpenCodeKey(ctx context.Context, user int64, slot cliworker.Slot, key string) error {
	w, ok := a.openCode()
	if !ok {
		return cliworker.ErrUnavailable
	}
	acct, err := a.s.Account(ctx, user)
	if err != nil {
		return err
	}
	return w.ImportOpenCodeKey(ctx, acct, slot, key)
}

func (a accountWorker) removeOpenCodeSlot(ctx context.Context, user int64, slot cliworker.Slot) (bool, error) {
	w, ok := a.openCode()
	if !ok {
		return false, cliworker.ErrUnavailable
	}
	acct, err := a.s.Account(ctx, user)
	if err != nil {
		return false, err
	}
	return w.RemoveOpenCodeSlot(ctx, acct, slot)
}

func (s *Service) openCodeInstalled() (bool, error) {
	ok, err := s.worker.openCodeInstalled()
	if err != nil {
		return false, fmt.Errorf("%w: %w", ErrNotReady, err)
	}
	return ok, nil
}

func (s *Service) withOpenCode(h accountHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		a, ok := parseOpenCodeHandle(r.PathValue("account"))
		if !ok {
			apierr.Write(w, http.StatusNotFound, apierr.CodeNotFound, "unknown CLI account")
			return
		}
		if !s.usable(w, r) {
			return
		}
		installed, err := s.openCodeInstalled()
		if err != nil {
			workerError(w, r, a, err)
			return
		}
		if !installed {
			apierr.Write(w, http.StatusServiceUnavailable, apierr.CodeCLINotInstalled, a.cli.Name()+" is not installed on this server",
				apierr.Params{"cli": a.cli.Name()})
			return
		}
		h(w, r, caller(r), a)
	}
}

func (s *Service) withAnyAccount(generic, openCode accountHandler) http.HandlerFunc {
	return s.ifOpenCode(s.withOpenCode(openCode), s.withAccount(generic))
}

func (s *Service) ifOpenCode(o, g http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := parseOpenCodeHandle(r.PathValue("account")); ok {
			o(w, r)
			return
		}
		g(w, r)
	}
}

func openCodeKey(raw string) (string, bool) {
	key := strings.TrimSpace(raw)
	if key == "" || len(key) > maxOpenCodeKey || !utf8.ValidString(key) {
		return "", false
	}
	if strings.IndexFunc(key, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return "", false
	}
	return key, true
}

func (s *Service) handleOpenCodeKey(w http.ResponseWriter, r *http.Request, user int64, a ref) {
	var req struct {
		Key string `json:"key"`
	}
	if !apierr.ReadJSON(w, r, &req, maxKeyBody) {
		return
	}
	key, ok := openCodeKey(req.Key)
	req.Key = ""
	if !ok {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeCLIOpenCodeKeyInvalid, "the key must be one line of up to 4096 bytes with no spaces",
			apierr.Params{"max": maxOpenCodeKey})
		return
	}
	ctx := context.WithoutCancel(r.Context())
	unlock := s.lockAccount(watchKey{user, a})
	defer unlock()
	s.mu.Lock()
	s.started[watchKey{user, a}] = time.Now()
	s.mu.Unlock()
	if err := s.worker.importOpenCodeKey(ctx, user, a.slot, key); err != nil {
		workerError(w, r, a, err)
		return
	}
	if st, err := s.worker.openCodeStatus(ctx, user, a.slot); err != nil || !st.LoggedIn {
		workerError(w, r, a, cliworker.ErrOpenCodeImportUnconfirmed)
		return
	}
	if err := s.markOpenCodeConnected(ctx, user, a, true); err != nil {
		serverError(w, r, err)
		return
	}
	s.respondAccount(ctx, w, r, user, a)
}

func (s *Service) handleOpenCodeCheck(w http.ResponseWriter, r *http.Request, user int64, a ref) {
	ctx := context.WithoutCancel(r.Context())
	unlock := s.lockAccount(watchKey{user, a})
	defer unlock()
	st, err := s.worker.openCodeStatus(ctx, user, a.slot)
	if err != nil {
		workerError(w, r, a, err)
		return
	}
	if st.LoggedIn {
		err = s.markOpenCodeConnected(ctx, user, a, false)
	} else {
		var known row
		var found bool
		known, found, err = s.load(ctx, user, a)
		switch {
		case err != nil || !found:
		case known.authMethod == openCodeFreeMethod:
			_, err = upsertConnected(ctx, s.db, user, a, openCodeFreeMethod)
			s.notifyChanged()
		default:
			err = s.setReconnect(ctx, known.pin())
		}
	}
	if err != nil {
		serverError(w, r, err)
		return
	}
	s.respondAccount(ctx, w, r, user, a)
}

func (s *Service) handleOpenCodeDisconnect(w http.ResponseWriter, r *http.Request, user int64, a ref) {
	ctx := context.WithoutCancel(r.Context())
	key := watchKey{user, a}
	unlock := s.lockAccount(key)
	defer unlock()
	if r.Context().Err() != nil {
		return
	}
	removed, err := s.worker.removeOpenCodeSlot(ctx, user, a.slot)
	if err != nil {
		workerError(w, r, a, err)
		return
	}
	s.mu.Lock()
	removed = removed || s.unrecorded[key]
	s.unrecorded[key] = removed
	s.mu.Unlock()
	if err := s.deleteOpenCodeRow(ctx, user, a, removed); err != nil {
		serverError(w, r, err)
		return
	}
	s.mu.Lock()
	delete(s.started, key)
	delete(s.unrecorded, key)
	s.mu.Unlock()
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) respondAccount(ctx context.Context, w http.ResponseWriter, r *http.Request, user int64, a ref) {
	out := Account{ID: a.handle(), CLI: a.cli, Slot: a.number(), Name: a.cli.Name(), Available: true, State: Disconnected, Limits: []cliworker.Limit{}}
	known, found, err := s.load(ctx, user, a)
	if err != nil {
		serverError(w, r, err)
		return
	}
	if found {
		out = known.fill(out)
	}
	writeJSON(w, http.StatusOK, out)
}

func openCodeEvent(action string, user int64, a ref) audit.Event {
	return audit.Event{Actor: user, Action: action, TargetType: audit.TargetUser, Target: user,
		Details: audit.Details{"cli": string(a.cli), "slot": a.number()}}
}

func (s *Service) markOpenCodeConnected(ctx context.Context, user int64, a ref, always bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	n, err := upsertConnected(ctx, tx, user, a, openCodeMethod)
	if err != nil {
		return err
	}
	if always || n > 0 {
		if err := audit.Record(ctx, tx, openCodeEvent(audit.CLIAccountConnected, user, a)); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.notifyChanged()
	return nil
}

func (s *Service) deleteOpenCodeRow(ctx context.Context, user int64, a ref, removedCredential bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `DELETE FROM cli_accounts WHERE user_id = ? AND cli = ? AND slot = ?`,
		user, string(a.cli), a.number())
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n > 0 || removedCredential {
		if err := audit.Record(ctx, tx, openCodeEvent(audit.CLIAccountDisconnected, user, a)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Service) withOpenCodeRefs(ctx context.Context, user int64, refs []ref) ([]ref, error) {
	installed, err := s.openCodeInstalled()
	if err != nil || !installed {
		return refs, err
	}
	rows, err := s.own(ctx, user, cliworker.OpenCode)
	if err != nil {
		return nil, err
	}
	shown := map[ref]bool{{cli: cliworker.OpenCode}: true}
	for _, r := range rows {
		shown[r.ref] = true
	}
	s.mu.Lock()
	for k, at := range s.started {
		if k.user == user && k.cli == cliworker.OpenCode && time.Since(at) < recentLogin {
			shown[k.ref] = true
		}
	}
	s.mu.Unlock()
	for n := 1; n <= maxSlot; n++ {
		if a := refOf(cliworker.OpenCode, n); shown[a] {
			refs = append(refs, a)
		}
	}
	return refs, nil
}

func (s *Service) createFreeOpenCode(ctx context.Context, user int64) (row, error) {
	a := ref{cli: cliworker.OpenCode}
	unlock := s.lockAccount(watchKey{user, a})
	defer unlock()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return row{}, err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, `INSERT INTO cli_accounts (user_id, cli, slot, state, auth_method) VALUES (?, ?, ?, 'connected', ?)
		ON CONFLICT (user_id, cli, slot) DO NOTHING`, user, string(a.cli), a.number(), openCodeFreeMethod)
	if err != nil {
		return row{}, err
	}
	if n, _ := res.RowsAffected(); n > 0 {
		if err := audit.Record(ctx, tx, openCodeEvent(audit.CLIAccountConnected, user, a)); err != nil {
			return row{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return row{}, err
	}
	s.notifyChanged()
	r, found, err := s.load(ctx, user, a)
	switch {
	case err != nil:
		return row{}, err
	case !found:
		return row{}, errors.New("the OpenCode account was disconnected")
	case r.node != 0:
		return row{}, errors.New("your OpenCode account runs on a computer that can't be reached now")
	}
	return r, nil
}
