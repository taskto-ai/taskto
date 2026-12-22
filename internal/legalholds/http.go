package legalholds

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

type placeRequest struct {
	Input
	Password string `json:"password"`
	Code     string `json:"code"`
}

type releaseRequest struct {
	Receipt  *Receipt `json:"receipt"`
	Shown    *Counts  `json:"shown"`
	Password string   `json:"password"`
	Code     string   `json:"code"`
}

func (r releaseRequest) confirmation() *Receipt {
	if r.Receipt == nil || r.Shown == nil {
		return r.Receipt
	}
	return r.Receipt.Shown(*r.Shown)
}

func (s *Service) Routes(mux *http.ServeMux, accounts *auth.Service) {
	const base = "/api/workspaces/{workspace}/legal-holds"
	admin := func(h http.HandlerFunc) http.Handler { return accounts.RequireAdminWhileSuspended(h) }
	mux.Handle("GET "+base, admin(s.handleList))
	mux.Handle("POST "+base, admin(s.handlePlace(accounts)))
	mux.Handle("POST "+base+"/{hold}/release-preview", admin(s.handlePreview))
	mux.Handle("POST "+base+"/{hold}/release", admin(s.handleRelease(accounts)))
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, r *http.Request, err error) {
	var api *apierr.Error
	if errors.As(err, &api) {
		apierr.WriteError(w, api)
		return
	}
	if r.Context().Err() == nil {
		slog.Error("legal holds: request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	}
	apierr.Internal(w)
}

func workspaceOf(r *http.Request) int64 {
	m, _ := auth.MembershipFrom(r.Context())
	return m.WorkspaceID
}

func (s *Service) handleList(w http.ResponseWriter, r *http.Request) {
	list, err := s.List(r.Context(), workspaceOf(r), r.URL.Query().Get("state"))
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Service) handlePlace(accounts *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req placeRequest
		if !apierr.ReadJSON(w, r, &req, maxBody) {
			return
		}
		in, err := Check(req.Input)
		if err != nil {
			fail(w, r, err)
			return
		}
		workspace := workspaceOf(r)
		var placed Hold
		done, err := accounts.Reauthenticate(w, r, req.Password, req.Code, func(ctx context.Context, tx *sql.Tx, user int64) (err error) {
			placed, err = s.PlaceTx(ctx, tx, workspace, user, in)
			return err
		})
		if err != nil {
			fail(w, r, err)
			return
		}
		if done {
			writeJSON(w, http.StatusCreated, placed)
		}
	}
}

func holdOf(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("hold"), 10, 64)
	if err != nil || id <= 0 {
		apierr.Write(w, http.StatusNotFound, apierr.CodeLegalHoldNotFound, "this legal hold doesn't exist in this workspace")
		return 0, false
	}
	return id, true
}

func (s *Service) handlePreview(w http.ResponseWriter, r *http.Request) {
	id, ok := holdOf(w, r)
	if !ok {
		return
	}
	u, _ := auth.UserFrom(r.Context())
	preview, err := s.Preview(r.Context(), workspaceOf(r), u.ID, id)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

func (s *Service) handleRelease(accounts *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req releaseRequest
		if !apierr.ReadJSON(w, r, &req, maxBody) {
			return
		}
		id, ok := holdOf(w, r)
		if !ok {
			return
		}
		workspace := workspaceOf(r)
		var released Hold
		done, err := accounts.Reauthenticate(w, r, req.Password, req.Code, func(ctx context.Context, tx *sql.Tx, user int64) (err error) {
			released, err = s.ReleaseTx(ctx, tx, workspace, user, id, req.confirmation())
			return err
		})
		if err != nil {
			fail(w, r, err)
			return
		}
		if done {
			writeJSON(w, http.StatusOK, released)
		}
	}
}
