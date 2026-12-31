package cliaccounts

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/unattended"
)

const (
	maxGoneBody = 4 << 10
	awayFor     = 45 * time.Second
	awayEvery   = time.Second
)

var errDeclaredGone = errors.New("the turn's worker was declared gone")

type WorkerTurns struct {
	Turns       int    `json:"turns"`
	Workspaces  int    `json:"workspaces"`
	OnComputers int    `json:"on_computers"`
	Worker      string `json:"worker"`
	Unconfirmed bool   `json:"unconfirmed"`
}

type WorkerTurnsGone struct {
	Turns int `json:"turns"`
}

type goneBody struct {
	Turns    int    `json:"turns"`
	Password string `json:"password"`
	Code     string `json:"code"`
}

func (s *Service) SetWorkerSocket(socket string) {
	s.presence = func(ctx context.Context) cliworker.Presence { return cliworker.PresenceAt(ctx, socket) }
}

func (s *Service) WorkerPresence(ctx context.Context) cliworker.Presence {
	if s.presence == nil {
		return cliworker.PresenceUnknown
	}
	return s.presence(ctx)
}

func (s *Service) unconfirmable(p cliworker.Presence) bool {
	return s.mode != Container || s.worker == nil || p == cliworker.PresenceAway
}

func (s *Service) WorkerAway(ctx context.Context) bool { return s.unconfirmable(s.WorkerPresence(ctx)) }

func (s *Service) goneRoutes(mux *http.ServeMux, a *auth.Service) {
	const path = "/api/workspaces/{workspace}/cli-worker/turns"
	mux.Handle("GET "+path, a.RequireOperator(http.HandlerFunc(s.handleWorkerTurns)))
	mux.Handle("POST "+path+"/gone", a.RequireOperator(s.handleTurnsGone(a)))
}

func (s *Service) handleWorkerTurns(w http.ResponseWriter, r *http.Request) {
	open, err := unattended.CountUnconfirmed(r.Context(), s.db)
	if err != nil {
		failGone(w, r, err)
		return
	}
	p := s.WorkerPresence(r.Context())
	writeGone(w, WorkerTurns{Turns: open.Turns, Workspaces: open.Workspaces, OnComputers: open.OnComputers, Worker: string(p), Unconfirmed: s.unconfirmable(p)})
}

func (s *Service) handleTurnsGone(a *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req goneBody
		if !apierr.ReadJSON(w, r, &req, maxGoneBody) {
			return
		}
		if err := s.staysAway(r.Context()); err != nil {
			failGone(w, r, err)
			return
		}
		var gone int
		done, err := a.Reauthenticate(w, r, req.Password, req.Code, func(ctx context.Context, tx *sql.Tx, user int64) (err error) {
			gone, err = s.declareGoneTx(ctx, tx, user, req.Turns)
			return err
		})
		if err != nil {
			failGone(w, r, err)
			return
		}
		if done {
			slog.InfoContext(r.Context(), "cli turn: the operator declared the turns of a removed CLI worker gone", "turns", gone)
			writeGone(w, WorkerTurnsGone{Turns: gone})
		}
	}
}

func (s *Service) staysAway(ctx context.Context) error {
	for until := time.Now().Add(s.awayFor); ; {
		if err := mustBeAway(s.WorkerPresence(ctx)); err != nil {
			return err
		}
		left := time.Until(until)
		if left <= 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(min(left, s.awayEvery)):
		}
	}
}

func (s *Service) shownAsLost(ctx context.Context, out *eventWriter, p conversations.Principal, turn string) bool {
	gone, err := unattended.IsGone(context.WithoutCancel(ctx), s.db, turn)
	if gone || err != nil {
		writeLost(ctx, out, p, turn, errDeclaredGone.Error(), err)
	}
	return gone || err != nil
}

func mustBeAway(p cliworker.Presence) error {
	switch p {
	case cliworker.PresenceAway:
		return nil
	case cliworker.PresenceAnswers:
		return apierr.New(http.StatusConflict, apierr.CodeCLIWorkerAnswers, "the CLI worker still answers: remove it first")
	}
	return apierr.New(http.StatusConflict, apierr.CodeCLIWorkerUnknown, "the server can't tell whether the CLI worker still answers")
}

func (s *Service) declareGoneTx(ctx context.Context, tx *sql.Tx, actor int64, seen int) (int, error) {
	if ok, err := auth.IsOperatorIn(ctx, tx, actor); err != nil {
		return 0, err
	} else if !ok {
		return 0, apierr.New(http.StatusForbidden, apierr.CodeOperatorOnly, "only the server's operator can do this")
	}
	open, err := unattended.CountUnconfirmed(ctx, tx)
	switch {
	case err != nil:
		return 0, err
	case open.Turns == 0 && open.OnComputers > 0:
		return 0, apierr.New(http.StatusConflict, apierr.CodeCLIWorkerTurnsPaired, "the turns that are left run on computers that are still paired")
	case open.Turns == 0:
		return 0, apierr.New(http.StatusConflict, apierr.CodeCLIWorkerTurnsNone, "no turn waits for the CLI worker")
	case open.Turns > seen:
		return 0, apierr.New(http.StatusConflict, apierr.CodeCLIWorkerTurnsChanged, "more turns wait for the CLI worker than were shown")
	}
	gone, err := unattended.DeclareGone(ctx, tx, s.kindOf, s.clock())
	if err != nil {
		return 0, err
	}
	var setup int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM workspaces WHERE is_setup = 1`).Scan(&setup); err != nil {
		return 0, err
	}
	return gone, audit.Record(ctx, tx, audit.Event{
		Workspace: setup, Actor: actor, Action: audit.CLIWorkerTurnsGone, TargetType: audit.TargetWorkspace, Target: setup,
		Details: audit.Details{"turns": gone, "workspaces": open.Workspaces},
	})
}

func (s *Service) StopGone(ctx context.Context) error {
	if s.mode != Container || s.worker == nil {
		return nil
	}
	owed, err := unattended.GoneStops(ctx, s.db, stopsBatch)
	if err != nil || len(owed) == 0 || s.WorkerPresence(ctx) == cliworker.PresenceAway {
		return err
	}
	var (
		wg                 sync.WaitGroup
		mu                 sync.Mutex
		confirmed, waiting []string
		failures           error
		unreachable        atomic.Bool
		slots              = make(chan struct{}, stopsAtOnce)
	)
	for _, g := range owed {
		slots <- struct{}{}
		if unreachable.Load() {
			break
		}
		wg.Go(func() {
			defer func() { <-slots }()
			over, err := s.endGone(ctx, g)
			if errors.Is(err, cliworker.ErrUnreachable) {
				unreachable.Store(true)
			}
			mu.Lock()
			defer mu.Unlock()
			if over {
				confirmed = append(confirmed, g.Turn)
				return
			}
			waiting = append(waiting, g.Turn)
			failures = errors.Join(failures, err)
		})
	}
	wg.Wait()
	return errors.Join(failures, unattended.GoneStopsTried(ctx, s.db, confirmed, waiting, s.clock()))
}

func (s *Service) endGone(ctx context.Context, g unattended.GoneStop) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, endWithin)
	defer cancel()
	end, err := s.worker.endAs(ctx, g.User, g.Identity, g.Turn)
	return err == nil && end.Over, err
}

func writeGone(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

func failGone(w http.ResponseWriter, r *http.Request, err error) {
	var api *apierr.Error
	if errors.As(err, &api) {
		apierr.WriteError(w, api)
		return
	}
	if r.Context().Err() == nil {
		slog.ErrorContext(r.Context(), "cli turn: the turns of a removed CLI worker", "err", err)
	}
	apierr.Internal(w)
}
