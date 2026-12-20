package uploadscan

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
)

const maxBody = 1 << 10

func (s *Service) Routes(mux *http.ServeMux, accounts *auth.Service) {
	const path = "/api/workspaces/{workspace}/upload-scan"
	mux.Handle("GET "+path, accounts.RequireAdmin(http.HandlerFunc(s.handleGet)))
	mux.Handle("PUT "+path, accounts.RequireAdmin(http.HandlerFunc(s.handleSet)))
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, r *http.Request, err error) {
	var api *apierr.Error
	if errors.As(err, &api) {
		apierr.WriteError(w, api)
		return
	}
	if r.Context().Err() == nil {
		slog.Error("upload scan: request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	}
	apierr.Internal(w)
}

func caller(r *http.Request) (workspace, user int64) {
	u, _ := auth.UserFrom(r.Context())
	m, _ := auth.MembershipFrom(r.Context())
	return m.WorkspaceID, u.ID
}

func (s *Service) handleGet(w http.ResponseWriter, r *http.Request) {
	workspace, _ := caller(r)
	setting, err := s.Get(r.Context(), workspace)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, setting)
}

func (s *Service) handleSet(w http.ResponseWriter, r *http.Request) {
	var in Input
	if !apierr.ReadJSON(w, r, &in, maxBody) {
		return
	}
	workspace, actor := caller(r)
	setting, err := s.Set(r.Context(), workspace, actor, in.Mode)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, setting)
}
