package agentprofiles

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"unicode/utf8"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
)

func (s *Store) Routes(mux *http.ServeMux, accounts *auth.Service) {
	const mine = "/api/me/workspaces/{workspace}/agents"
	const team = "/api/workspaces/{workspace}/spaces/{space}/agents"
	const company = "/api/workspaces/{workspace}/agents"
	mux.Handle("GET "+company+"/available", accounts.RequireMember(http.HandlerFunc(s.available)))
	s.group(mux, mine, ScopeUser, accounts.RequireMember, accounts.RequireMember)
	s.group(mux, team, ScopeSpace,
		func(next http.Handler) http.Handler { return s.spaces.RequireSpace(access.Read, next) },
		func(next http.Handler) http.Handler { return s.spaces.RequireSpace(access.Write, next) })
	s.group(mux, company, ScopeWorkspace, accounts.RequireMember, accounts.RequireAdmin)
}

func (s *Store) available(w http.ResponseWriter, r *http.Request) {
	m, _ := auth.MembershipFrom(r.Context())
	user, _ := auth.UserFrom(r.Context())
	list, err := s.Available(r.Context(), m.WorkspaceID, user.ID)
	reply(w, http.StatusOK, AvailableAgents{Agents: list}, err)
}

func (s *Store) group(mux *http.ServeMux, base string, scope Scope, read, write func(http.Handler) http.Handler) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		m, _ := auth.MembershipFrom(ctx)
		user, _ := auth.UserFrom(ctx)
		o := Owner{WorkspaceID: m.WorkspaceID, Scope: scope}
		switch scope {
		case ScopeUser:
			o.UserID = user.ID
		case ScopeSpace:
			sp, ok := access.SpaceFrom(ctx)
			if !ok || sp.Kind != access.Shared {
				apierr.Write(w, http.StatusNotFound, apierr.CodeSpaceNotFound, access.ErrNotFound.Error())
				return
			}
			o.SpaceID, o.SpaceGeneration = sp.ID, sp.Generation
		}
		id, _ := strconv.ParseInt(r.PathValue("agent"), 10, 64)
		switch r.Method {
		case http.MethodGet, http.MethodHead:
			list, err := s.List(ctx, o, user.ID)
			reply(w, http.StatusOK, ProfileList{Agents: list}, err)
		case http.MethodDelete:
			reply(w, http.StatusNoContent, nil, s.Delete(ctx, o, user.ID, id))
		default:
			var changes Changes
			if !readChanges(w, r, &changes) {
				return
			}
			if r.Method == http.MethodPost {
				p, err := s.Create(ctx, o, user.ID, changes)
				reply(w, http.StatusCreated, p, err)
			} else {
				p, err := s.Update(ctx, o, user.ID, id, changes)
				reply(w, http.StatusOK, p, err)
			}
		}
	})
	mux.Handle("GET "+base, read(handler))
	mux.Handle("POST "+base, write(handler))
	mux.Handle("PATCH "+base+"/{agent}", write(handler))
	mux.Handle("DELETE "+base+"/{agent}", write(handler))
}

func readChanges(w http.ResponseWriter, r *http.Request, c *Changes) bool {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 128<<10))
	if err != nil || !utf8.Valid(data) || !json.Valid(data) {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body")
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(c); err != nil {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body")
		return false
	}
	return true
}

func reply(w http.ResponseWriter, status int, value any, err error) {
	if err != nil {
		var api *apierr.Error
		if errors.As(err, &api) {
			apierr.WriteError(w, api)
			return
		}
		slog.Error("agent profiles: request failed", "err", err)
		apierr.Internal(w)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	if status == http.StatusNoContent {
		w.WriteHeader(status)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
