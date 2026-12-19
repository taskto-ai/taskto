package quota

import (
	"encoding/json"
	"log/slog"
	"net/http"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
)

func (s *Service) Routes(mux *http.ServeMux, accounts *auth.Service) {
	mux.Handle("GET /api/workspaces/{workspace}/usage", accounts.RequireAdmin(http.HandlerFunc(s.handleUsage)))
	mux.Handle("GET /api/workspaces/{workspace}/usage/me", accounts.RequireMember(http.HandlerFunc(s.handleMine)))
}

func (s *Service) handleUsage(w http.ResponseWriter, r *http.Request) {
	m, _ := auth.MembershipFrom(r.Context())
	rep, err := s.Usage(r.Context(), m.WorkspaceID)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, rep)
}

func (s *Service) handleMine(w http.ResponseWriter, r *http.Request) {
	m, _ := auth.MembershipFrom(r.Context())
	u, _ := auth.UserFrom(r.Context())
	eff, err := s.Effective(r.Context(), s.db, m.WorkspaceID)
	if err != nil {
		fail(w, r, err)
		return
	}
	space, ok, err := s.mine(r.Context(), m.WorkspaceID, u.ID, eff.Limits)
	if err != nil {
		fail(w, r, err)
		return
	}
	reply := struct {
		Quota   Limits      `json:"quota"`
		Sources Sources     `json:"quota_sources"`
		Space   *SpaceUsage `json:"space"`
	}{Quota: eff.Limits, Sources: eff.Sources}
	if ok {
		reply.Space = &space
	}
	writeJSON(w, reply)
}

func fail(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() != nil {
		return
	}
	slog.Error("quota: request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	apierr.Internal(w)
}

func writeJSON(w http.ResponseWriter, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		slog.Error("quota: encode response", "err", err)
		apierr.Internal(w)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(append(body, '\n'))
}
