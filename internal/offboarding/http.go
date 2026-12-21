package offboarding

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
)

func (s *Service) Routes(mux *http.ServeMux, accounts *auth.Service) {
	mux.Handle("GET /api/workspaces/{workspace}/members/{user}/offboarding", accounts.RequireAdmin(http.HandlerFunc(s.handleReport)))
}

func (s *Service) handleReport(w http.ResponseWriter, r *http.Request) {
	admin, _ := auth.UserFrom(r.Context())
	m, _ := auth.MembershipFrom(r.Context())
	user, err := strconv.ParseInt(r.PathValue("user"), 10, 64)
	if err != nil || user <= 0 {
		apierr.WriteError(w, ErrMemberMissing)
		return
	}
	report, err := s.Report(r.Context(), m.WorkspaceID, admin.ID, user)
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
		slog.Error("offboarding: request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	}
	apierr.Internal(w)
}
