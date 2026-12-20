package workspacedeletion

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
	const path = "/api/workspaces/{workspace}/deletion"
	operator := func(h http.HandlerFunc) http.Handler { return accounts.RequireOperatorOverWorkspace(h) }
	mux.Handle("GET "+path, operator(s.handleGet))
	mux.Handle("POST "+path, operator(s.handleRequest(accounts)))
	mux.Handle("DELETE "+path, operator(s.handleCancel(accounts)))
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
		slog.Error("workspace deletion: request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	}
	apierr.Internal(w)
}

func workspaceOf(r *http.Request) int64 {
	id, _ := strconv.ParseInt(r.PathValue("workspace"), 10, 64)
	return id
}

func (s *Service) handleGet(w http.ResponseWriter, r *http.Request) {
	d, err := s.Current(r.Context(), workspaceOf(r))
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
		workspace := workspaceOf(r)
		var requested Deletion
		done, err := accounts.Reauthenticate(w, r, req.Password, req.Code, func(ctx context.Context, tx *sql.Tx, user int64) (err error) {
			requested, err = s.RequestTx(ctx, tx, user, workspace, req.Request)
			return err
		})
		if err != nil {
			fail(w, r, err)
			return
		}
		if done {
			s.endStreams(context.WithoutCancel(r.Context()), workspace)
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
		workspace := workspaceOf(r)
		var cancelled Deletion
		done, err := accounts.Reauthenticate(w, r, req.Password, req.Code, func(ctx context.Context, tx *sql.Tx, user int64) (err error) {
			cancelled, err = s.CancelTx(ctx, tx, user, workspace)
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
