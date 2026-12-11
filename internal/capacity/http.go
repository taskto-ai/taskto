package capacity

import (
	"encoding/json"
	"log/slog"
	"net/http"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
)

func (s *Service) Routes(mux *http.ServeMux, accounts *auth.Service) {
	mux.Handle("GET /api/workspaces/{workspace}/capacity", accounts.RequireOperator(http.HandlerFunc(s.handle)))
}

func (s *Service) handle(w http.ResponseWriter, r *http.Request) {
	m, _ := auth.MembershipFrom(r.Context())
	report := s.Report(r.Context(), m.WorkspaceID)
	if r.Context().Err() != nil {
		return
	}
	body, err := json.Marshal(report)
	if err != nil {
		slog.Error("capacity: encode response", "err", err)
		apierr.Internal(w)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(append(body, '\n'))
}
