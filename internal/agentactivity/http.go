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
	mux.Handle("GET /api/workspaces/{workspace}/agent-activity/settings", accounts.RequireAdmin(http.HandlerFunc(s.handleSettings)))
	mux.Handle("PUT /api/workspaces/{workspace}/agent-activity/settings", accounts.RequireAdmin(http.HandlerFunc(s.handleSetSettings)))
	mux.Handle("GET /api/workspaces/{workspace}/agent-activity/me", accounts.RequireMember(http.HandlerFunc(s.handleMine)))
	mux.Handle("GET /api/workspaces/{workspace}/agent-activity/notice", accounts.RequireMember(http.HandlerFunc(s.handleNotice)))
	mux.Handle("POST /api/workspaces/{workspace}/agent-activity/notice", accounts.RequireMember(http.HandlerFunc(s.handleAcknowledge)))
}

func (s *Service) handleMine(w http.ResponseWriter, r *http.Request) {
	u, _ := auth.UserFrom(r.Context())
	m, _ := auth.MembershipFrom(r.Context())
	q := r.URL.Query()
	from, to, err := s.dayRange(viewRequest{From: q.Get("from"), To: q.Get("to")})
	if err != nil {
		fail(w, r, err)
		return
	}
	mine, err := s.Mine(r.Context(), m.WorkspaceID, u.ID, from, to)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, mine)
}

func (s *Service) handleNotice(w http.ResponseWriter, r *http.Request) {
	u, _ := auth.UserFrom(r.Context())
	m, _ := auth.MembershipFrom(r.Context())
	notice, err := s.Notice(r.Context(), m.WorkspaceID, u.ID)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, notice)
}

func (s *Service) handleAcknowledge(w http.ResponseWriter, r *http.Request) {
	var in NoticeSeen
	if !apierr.ReadJSON(w, r, &in, maxBody) {
		return
	}
	u, _ := auth.UserFrom(r.Context())
	m, _ := auth.MembershipFrom(r.Context())
	notice, err := s.AcknowledgeNotice(r.Context(), m.WorkspaceID, u.ID, in.Version)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, notice)
}

func (s *Service) handleSettings(w http.ResponseWriter, r *http.Request) {
	u, _ := auth.UserFrom(r.Context())
	m, _ := auth.MembershipFrom(r.Context())
	settings, err := s.Settings(r.Context(), m.WorkspaceID, u.ID)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, settings)
}

func (s *Service) handleSetSettings(w http.ResponseWriter, r *http.Request) {
	var in SettingsInput
	if !apierr.ReadJSON(w, r, &in, maxBody) {
		return
	}
	u, _ := auth.UserFrom(r.Context())
	m, _ := auth.MembershipFrom(r.Context())
	settings, err := s.SetSettings(r.Context(), m.WorkspaceID, u.ID, in)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, settings)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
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
	writeJSON(w, report)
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
