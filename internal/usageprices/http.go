package usageprices

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
)

const maxBody = 256 << 10

func (s *Service) Routes(mux *http.ServeMux, accounts *auth.Service) {
	const base = "/api/workspaces/{workspace}/usage-prices"
	admin := func(h http.HandlerFunc) http.Handler { return accounts.RequireAdmin(h) }
	mux.Handle("GET "+base, admin(s.handleGet))
	mux.Handle("PUT "+base, admin(s.handlePut()))
	mux.Handle("GET "+base+"/estimate", admin(s.handleEstimate))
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
		slog.Error("usage prices: request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	}
	apierr.Internal(w)
}

func caller(r *http.Request) (workspaceID, userID int64) {
	u, _ := auth.UserFrom(r.Context())
	m, _ := auth.MembershipFrom(r.Context())
	return m.WorkspaceID, u.ID
}

func (s *Service) handleGet(w http.ResponseWriter, r *http.Request) {
	ws, _ := caller(r)
	var version int64
	if v := r.URL.Query().Get("version"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n < 1 {
			apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "version is a number from 1")
			return
		}
		version = n
	}
	table, err := s.Table(r.Context(), ws, version)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, table)
}

func (s *Service) handlePut() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var change Change
		if !apierr.ReadJSON(w, r, &change, maxBody) {
			return
		}
		ws, user := caller(r)
		table, err := s.Replace(r.Context(), ws, user, change)
		if err != nil {
			fail(w, r, err)
			return
		}
		writeJSON(w, table)
	}
}

func (s *Service) handleEstimate(w http.ResponseWriter, r *http.Request) {
	ws, _ := caller(r)
	q := r.URL.Query()
	report, err := s.Estimate(r.Context(), ws, q.Get("from"), q.Get("to"))
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, report)
}
