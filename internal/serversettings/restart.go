package serversettings

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"maps"
	"net/http"

	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
)

type RestartReason string

const (
	RestartProgram     RestartReason = "program"
	RestartHostConfig  RestartReason = "host_config"
	RestartAddress     RestartReason = "address"
	RestartAlready     RestartReason = "already"
	RestartUnavailable RestartReason = "unavailable"
)

type RestartRefusal struct {
	Reason RestartReason
	Err    error
}

func (e *RestartRefusal) Error() string {
	if e.Err == nil {
		return "the server can't restart: " + string(e.Reason)
	}
	return "the server can't restart: " + string(e.Reason) + ": " + e.Err.Error()
}

func (e *RestartRefusal) Unwrap() error { return e.Err }

type Restarter interface {
	Check(ctx context.Context) error
	Restart()
}

type RestartStatus struct {
	Instance         string   `json:"instance"`
	Pending          []string `json:"pending" apitypes:"nonnull"`
	ProvidersPending bool     `json:"providers_pending"`
	RunningTurns     int      `json:"running_turns"`
}

type RestartStarted struct {
	Instance string `json:"instance"`
}

func (s *Service) EnableRestart(r Restarter) { s.restart = r }

func (s *Service) SetRunningTurns(count func() int) { s.runningTurns = count }

func (s *Service) restartStatus(ctx context.Context, list List) *RestartStatus {
	if s.restart == nil {
		return nil
	}
	out := &RestartStatus{Instance: s.instance, Pending: []string{}}
	for _, item := range list.Settings {
		if item.PendingRestart {
			out.Pending = append(out.Pending, item.Name)
		}
	}
	waiting, err := s.providersPending(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "server settings: reading whether the sign-in providers wait for a restart", "err", err)
	}
	out.ProvidersPending = waiting
	if s.runningTurns != nil {
		out.RunningTurns = s.runningTurns()
	}
	return out
}

func (s *Service) providersPending(ctx context.Context) (bool, error) {
	if s.pinnedProviders() != "" {
		return false, nil
	}
	saved, err := s.loadRows(ctx, s.db)
	if err != nil {
		return false, err
	}
	rows, err := s.sso.List(ctx, s.db)
	if err != nil {
		return false, err
	}
	s.mu.RLock()
	running, runningURL := maps.Clone(s.runningSSO), s.runningSSOURL
	s.mu.RUnlock()
	return providersWait(rows, s.build(saved).cfg.PublicURL, running, runningURL), nil
}

func (s *Service) handleRestart(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1024))
	if err != nil {
		badBody(w)
		return
	}
	fields, err := exactObject(data, "instance")
	var instance string
	if err != nil || json.Unmarshal(fields["instance"], &instance) != nil || instance == "" {
		badBody(w)
		return
	}
	if !s.take(r.Context()) {
		return
	}
	defer func() { <-s.apply }()
	user, _ := auth.UserFrom(r.Context())
	if err := s.askRestart(r.Context(), user.ID, instance); err != nil {
		writeFailure(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	_ = json.NewEncoder(w).Encode(RestartStarted{Instance: s.instance})
	s.restart.Restart()
}

func (s *Service) askRestart(ctx context.Context, actor int64, instance string) error {
	switch {
	case s.restart == nil:
		return &RestartRefusal{Reason: RestartUnavailable}
	case instance != s.instance || s.restarting:
		return &RestartRefusal{Reason: RestartAlready}
	}
	if err := s.restart.Check(ctx); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := s.requireOperator(ctx, tx, actor); err != nil {
		return err
	}
	var setup int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM workspaces WHERE is_setup = 1`).Scan(&setup); err != nil {
		return err
	}
	if err := audit.Record(ctx, tx, audit.Event{Workspace: setup, Actor: actor, Action: audit.ServerRestarted,
		TargetType: audit.TargetWorkspace, Target: setup}); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.restarting = true
	return nil
}
