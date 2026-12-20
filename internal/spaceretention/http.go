package spaceretention

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
)

const maxBody = 4 << 10

type previewRequest struct {
	SpaceGeneration int64 `json:"space_generation"`
	KeepDays        int64 `json:"keep_days"`
}

type setRequest struct {
	SpaceGeneration int64           `json:"space_generation"`
	KeepDays        json.RawMessage `json:"keep_days"`
	Version         int64           `json:"version"`
	Receipt         *Receipt        `json:"receipt"`
	Password        string          `json:"password"`
	Code            string          `json:"code"`
}

func (r setRequest) change() (Change, bool) {
	in := Change{SpaceGeneration: r.SpaceGeneration, Version: r.Version, Receipt: r.Receipt}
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
	const base = "/api/workspaces/{workspace}/spaces/{space}/retention"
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
		slog.Error("space retention: request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	}
	apierr.Internal(w)
}

func caller(r *http.Request) (workspace, user int64) {
	u, _ := auth.UserFrom(r.Context())
	m, _ := auth.MembershipFrom(r.Context())
	return m.WorkspaceID, u.ID
}

func spaceOf(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("space"), 10, 64)
	if err != nil || id <= 0 {
		apierr.Write(w, http.StatusNotFound, apierr.CodeSpaceNotFound, "this shared space doesn't exist in this workspace")
		return 0, false
	}
	return id, true
}

func (s *Service) handleGet(w http.ResponseWriter, r *http.Request) {
	space, ok := spaceOf(w, r)
	if !ok {
		return
	}
	workspace, user := caller(r)
	window, err := s.Get(r.Context(), workspace, user, space)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, window)
}

func (s *Service) handlePreview(w http.ResponseWriter, r *http.Request) {
	space, ok := spaceOf(w, r)
	if !ok {
		return
	}
	var req previewRequest
	if !apierr.ReadJSON(w, r, &req, maxBody) {
		return
	}
	workspace, user := caller(r)
	preview, err := s.Preview(r.Context(), workspace, user, space, req.SpaceGeneration, req.KeepDays)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, preview)
}

func (s *Service) handleSet(accounts *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		space, ok := spaceOf(w, r)
		if !ok {
			return
		}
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
			window, err = s.SetTx(ctx, tx, workspace, user, space, change)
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
