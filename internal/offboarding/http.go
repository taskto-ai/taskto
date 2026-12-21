package offboarding

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
)

const maxBody = 1 << 10

func (s *Service) Routes(mux *http.ServeMux, accounts *auth.Service) {
	mux.Handle("POST /api/workspaces/{workspace}/members/{user}/offboarding/view", accounts.RequireAdmin(http.HandlerFunc(s.handleView)))
}

func readEmptyBody(w http.ResponseWriter, r *http.Request) bool {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBody))
	if err != nil {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body")
		return false
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return true
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	var none struct{}
	return apierr.ReadJSON(w, r, &none, maxBody)
}

func (s *Service) handleView(w http.ResponseWriter, r *http.Request) {
	admin, _ := auth.UserFrom(r.Context())
	m, _ := auth.MembershipFrom(r.Context())
	user, err := strconv.ParseInt(r.PathValue("user"), 10, 64)
	if err != nil || user <= 0 {
		apierr.WriteError(w, ErrMemberMissing)
		return
	}
	if !readEmptyBody(w, r) {
		return
	}
	report, err := s.View(r.Context(), m.WorkspaceID, admin.ID, user)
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
