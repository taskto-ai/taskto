package loadstats

import (
	"encoding/json"
	"log/slog"
	"net/http"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
)

func (s *Stats) Routes(mux *http.ServeMux, accounts *auth.Service) {
	mux.Handle("GET /api/workspaces/{workspace}/capacity/load", accounts.RequireOperator(http.HandlerFunc(s.handle)))
}

func (s *Stats) handle(w http.ResponseWriter, r *http.Request) {
	report := s.Report()
	report.Gauges = s.Gauges(r.Context())
	body, err := json.Marshal(report)
	if err != nil {
		slog.Error("loadstats: encode response", "err", err)
		apierr.Internal(w)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(append(body, '\n'))
}
