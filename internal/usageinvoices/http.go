package usageinvoices

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
)

const maxBody = 4 << 10

func (s *Service) Routes(mux *http.ServeMux, accounts *auth.Service) {
	const base = "/api/workspaces/{workspace}/usage-invoices"
	admin := func(h http.HandlerFunc) http.Handler { return accounts.RequireAdmin(h) }
	mux.Handle("GET "+base, admin(s.handleReport))
	mux.Handle("PUT "+base+"/{month}/{engine}", admin(s.handleSet))
	mux.Handle("DELETE "+base+"/{month}/{engine}", admin(s.handleClear))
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
		slog.Error("usage invoices: request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	}
	apierr.Internal(w)
}

func caller(r *http.Request) (workspace, user int64) {
	u, _ := auth.UserFrom(r.Context())
	m, _ := auth.MembershipFrom(r.Context())
	return m.WorkspaceID, u.ID
}

func (s *Service) handleReport(w http.ResponseWriter, r *http.Request) {
	workspace, _ := caller(r)
	q := r.URL.Query()
	report, err := s.Report(r.Context(), workspace, q.Get("from"), q.Get("to"))
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, report)
}

func (s *Service) handleSet(w http.ResponseWriter, r *http.Request) {
	var in Input
	if !apierr.ReadJSON(w, r, &in, maxBody) {
		return
	}
	workspace, actor := caller(r)
	row, err := s.Set(r.Context(), workspace, actor, r.PathValue("month"), r.PathValue("engine"), in.Amount)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, row)
}

func (s *Service) handleClear(w http.ResponseWriter, r *http.Request) {
	workspace, actor := caller(r)
	if err := s.Clear(r.Context(), workspace, actor, r.PathValue("month"), r.PathValue("engine")); err != nil {
		fail(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}
