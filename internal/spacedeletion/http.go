package spacedeletion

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

type requestBody struct {
	Request
	Password string `json:"password"`
	Code     string `json:"code"`
}

type cancelBody struct {
	Password string `json:"password"`
	Code     string `json:"code"`
}

func (s *Service) Routes(mux *http.ServeMux, accounts *auth.Service) {
	const path = "/api/workspaces/{workspace}/spaces/{space}/deletion"
	admin := func(h http.HandlerFunc) http.Handler { return accounts.RequireAdmin(h) }
	mux.Handle("GET "+path, admin(s.handleGet))
	mux.Handle("POST "+path, admin(s.handleRequest(accounts)))
	mux.Handle("DELETE "+path, admin(s.handleCancel(accounts)))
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
		slog.Error("space deletion: request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	}
	apierr.Internal(w)
}

func target(w http.ResponseWriter, r *http.Request) (workspace, space int64, ok bool) {
	m, _ := auth.MembershipFrom(r.Context())
	space, err := strconv.ParseInt(r.PathValue("space"), 10, 64)
	if err != nil || space <= 0 {
		apierr.Write(w, http.StatusNotFound, apierr.CodeSpaceNotFound, "shared space not found")
		return 0, 0, false
	}
	return m.WorkspaceID, space, true
}

func (s *Service) handleGet(w http.ResponseWriter, r *http.Request) {
	workspace, space, ok := target(w, r)
	if !ok {
		return
	}
	d, err := s.Current(r.Context(), workspace, space)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

func (s *Service) handleRequest(accounts *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req requestBody
		if !apierr.ReadJSON(w, r, &req, maxBody) {
			return
		}
		workspace, space, ok := target(w, r)
		if !ok {
			return
		}
		var requested Deletion
		done, err := accounts.Reauthenticate(w, r, req.Password, req.Code, func(ctx context.Context, tx *sql.Tx, user int64) (err error) {
			requested, err = s.RequestTx(ctx, tx, workspace, user, space, req.Request)
			return err
		})
		if err != nil {
			fail(w, r, err)
			return
		}
		if done {
			writeJSON(w, http.StatusCreated, requested)
		}
	}
}

func (s *Service) handleCancel(accounts *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req cancelBody
		if !apierr.ReadJSON(w, r, &req, maxBody) {
			return
		}
		workspace, space, ok := target(w, r)
		if !ok {
			return
		}
		var cancelled Deletion
		done, err := accounts.Reauthenticate(w, r, req.Password, req.Code, func(ctx context.Context, tx *sql.Tx, user int64) (err error) {
			cancelled, err = s.CancelTx(ctx, tx, workspace, user, space)
			return err
		})
		if err != nil {
			fail(w, r, err)
			return
		}
		if done {
			writeJSON(w, http.StatusOK, cancelled)
		}
	}
}
