package serversettings

import (
	"encoding/json"
	"log/slog"
	"net/http"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
)

func Routes(mux *http.ServeMux, accounts *auth.Service, s *Service) {
	list := accounts.RequireOperator(http.HandlerFunc(s.handleList))
	mux.Handle("GET /api/workspaces/{workspace}/server-settings", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		list.ServeHTTP(w, r)
	}))
}

func (s *Service) handleList(w http.ResponseWriter, r *http.Request) {
	list, err := s.Settings(r.Context())
	if err != nil {
		slog.ErrorContext(r.Context(), "server settings: reading them", "err", err)
		apierr.Internal(w)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(list)
}
