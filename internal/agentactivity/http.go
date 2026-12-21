package agentactivity

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
)

const (
	MaxRangeDays     = 92
	DefaultRangeDays = 30
	maxBody          = 1 << 10
)

func (s *Service) Routes(mux *http.ServeMux, accounts *auth.Service) {
	mux.Handle("POST /api/workspaces/{workspace}/agent-activity/view", accounts.RequireAdmin(http.HandlerFunc(s.handleView)))
}

func rangeError() *apierr.Error {
	return apierr.New(http.StatusBadRequest, apierr.CodeAgentActivityRange, "the dates must be days, the start not after the end, covering at most 92 days and none before the last 400", apierr.Params{"max": MaxRangeDays, "retention": retentionDays})
}

type viewRequest struct {
	From string `json:"from"`
	To   string `json:"to"`
}

func (s *Service) dayRange(req viewRequest) (from, to string, err error) {
	today := s.now().UTC().Truncate(24 * time.Hour)
	end, start := today, today.AddDate(0, 0, -(DefaultRangeDays-1))
	if req.To != "" {
		if end, err = time.Parse(dayFormat, req.To); err != nil {
			return "", "", rangeError()
		}
		start = end.AddDate(0, 0, -(DefaultRangeDays - 1))
	}
	if req.From != "" {
		if start, err = time.Parse(dayFormat, req.From); err != nil {
			return "", "", rangeError()
		}
	}
	oldest := today.AddDate(0, 0, -retentionDays)
	if start.After(end) || start.Before(oldest) || end.Sub(start) >= MaxRangeDays*24*time.Hour {
		return "", "", rangeError()
	}
	return start.Format(dayFormat), end.Format(dayFormat), nil
}

func readViewRequest(w http.ResponseWriter, r *http.Request) (viewRequest, bool) {
	var req viewRequest
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body")
		return req, false
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return req, true
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	return req, apierr.ReadJSON(w, r, &req, maxBody)
}

func (s *Service) handleView(w http.ResponseWriter, r *http.Request) {
	u, _ := auth.UserFrom(r.Context())
	m, _ := auth.MembershipFrom(r.Context())
	req, ok := readViewRequest(w, r)
	if !ok {
		return
	}
	from, to, err := s.dayRange(req)
	if err != nil {
		fail(w, r, err)
		return
	}
	report, err := s.View(r.Context(), m.WorkspaceID, u.ID, from, to)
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
