package auditretention

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
)

const maxBody = 4 << 10

type previewRequest struct {
	KeepDays int64 `json:"keep_days"`
}

type setRequest struct {
	KeepDays json.RawMessage `json:"keep_days"`
	Version  int64           `json:"version"`
	Receipt  *Receipt        `json:"receipt"`
	Password string          `json:"password"`
	Code     string          `json:"code"`
}

func (r setRequest) change() (Change, bool) {
	in := Change{Version: r.Version, Receipt: r.Receipt}
	if len(r.KeepDays) == 0 {
		return in, false
	}
	if string(r.KeepDays) == "null" {
		return in, true
	}
	var days int64
	if err := json.Unmarshal(r.KeepDays, &days); err != nil {
		return in, false
	}
	in.KeepDays = &days
	return in, true
}

func (s *Service) Routes(mux *http.ServeMux, accounts *auth.Service) {
	const base = "/api/workspaces/{workspace}/audit-retention"
	admin := func(h http.HandlerFunc) http.Handler { return accounts.RequireAdmin(h) }
	mux.Handle("GET "+base, admin(s.handleGet))
	mux.Handle("POST "+base+"/preview", admin(s.handlePreview))
	mux.Handle("PUT "+base, admin(s.handleSet(accounts)))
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
		slog.Error("audit retention: request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	}
	apierr.Internal(w)
}

func caller(r *http.Request) (workspace, user int64) {
	u, _ := auth.UserFrom(r.Context())
	m, _ := auth.MembershipFrom(r.Context())
	return m.WorkspaceID, u.ID
}

func (s *Service) handleGet(w http.ResponseWriter, r *http.Request) {
	workspace, user := caller(r)
	window, err := s.Get(r.Context(), workspace, user)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, window)
}

func (s *Service) handlePreview(w http.ResponseWriter, r *http.Request) {
	var req previewRequest
	if !apierr.ReadJSON(w, r, &req, maxBody) {
		return
	}
	workspace, user := caller(r)
	preview, err := s.Preview(r.Context(), workspace, user, req.KeepDays)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, preview)
}

func (s *Service) handleSet(accounts *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req setRequest
		if !apierr.ReadJSON(w, r, &req, maxBody) {
			return
		}
		change, ok := req.change()
		if !ok {
			apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body: keep_days is a whole number of days, or null to clear the window")
			return
		}
		workspace, _ := caller(r)
		var window Window
		done, err := accounts.Reauthenticate(w, r, req.Password, req.Code, func(ctx context.Context, tx *sql.Tx, user int64) (err error) {
			window, err = s.SetTx(ctx, tx, workspace, user, change)
			return err
		})
		if err != nil {
			fail(w, r, err)
			return
		}
		if done {
			writeJSON(w, window)
		}
	}
}
