package agentactivity

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
)

const (
	MaxRangeDays     = 92
	DefaultRangeDays = 30
)

func (s *Service) Routes(mux *http.ServeMux, accounts *auth.Service) {
	mux.Handle("GET /api/workspaces/{workspace}/agent-activity", accounts.RequireAdmin(http.HandlerFunc(s.handleGet)))
}

func rangeError() *apierr.Error {
	return apierr.New(http.StatusBadRequest, apierr.CodeAgentActivityRange, "the dates must be days, the start not after the end, covering at most 92 days and none before the last 400", apierr.Params{"max": MaxRangeDays, "retention": retentionDays})
}

func (s *Service) dayRange(r *http.Request) (from, to string, err error) {
	today := s.now().UTC().Truncate(24 * time.Hour)
	end, start := today, today.AddDate(0, 0, -(DefaultRangeDays-1))
	query := r.URL.Query()
	if v := query.Get("to"); v != "" {
		if end, err = time.Parse(dayFormat, v); err != nil {
			return "", "", rangeError()
		}
		start = end.AddDate(0, 0, -(DefaultRangeDays - 1))
	}
	if v := query.Get("from"); v != "" {
		if start, err = time.Parse(dayFormat, v); err != nil {
			return "", "", rangeError()
		}
	}
	oldest := today.AddDate(0, 0, -retentionDays)
	if start.After(end) || start.Before(oldest) || end.Sub(start) >= MaxRangeDays*24*time.Hour {
		return "", "", rangeError()
	}
	return start.Format(dayFormat), end.Format(dayFormat), nil
}

func (s *Service) handleGet(w http.ResponseWriter, r *http.Request) {
	u, _ := auth.UserFrom(r.Context())
	m, _ := auth.MembershipFrom(r.Context())
	from, to, err := s.dayRange(r)
	if err != nil {
		fail(w, r, err)
		return
	}
	report, err := s.Report(r.Context(), m.WorkspaceID, u.ID, from, to)
	if err != nil {
		fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(report)
}

func fail(w http.ResponseWriter, r *http.Request, err error) {
	var api *apierr.Error
	if errors.As(err, &api) {
		apierr.WriteError(w, api)
		return
	}
	if r.Context().Err() == nil {
		slog.Error("agent activity: request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	}
	apierr.Internal(w)
}
