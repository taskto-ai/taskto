package scimgroups

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
)

func (s *Service) Routes(mux *http.ServeMux, accounts *auth.Service) {
	const base = "/api/workspaces/{workspace}/scim/mappings"
	mux.Handle("GET "+base, guarded(accounts, s.list))
	mux.Handle("PUT "+base+"/{group}/role", guarded(accounts, s.setRole))
	mux.Handle("DELETE "+base+"/{group}/role", guarded(accounts, s.clearRole))
	mux.Handle("PUT "+base+"/{group}/spaces/{space}", guarded(accounts, s.setSpace))
	mux.Handle("DELETE "+base+"/{group}/spaces/{space}", guarded(accounts, s.clearSpace))
}

func guarded(accounts *auth.Service, next http.HandlerFunc) http.Handler {
	admin := accounts.RequireAdmin(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		admin.ServeHTTP(w, r)
	})
}

func workspaceOf(r *http.Request) int64 {
	id, _ := strconv.ParseInt(r.PathValue("workspace"), 10, 64)
	return id
}

func ids(w http.ResponseWriter, r *http.Request, names ...string) ([]int64, bool) {
	out := make([]int64, len(names))
	for i, name := range names {
		id, err := strconv.ParseInt(r.PathValue(name), 10, 64)
		if err != nil || id <= 0 {
			if name == "space" {
				apierr.Write(w, http.StatusNotFound, apierr.CodeSpaceNotFound, "space not found")
			} else {
				apierr.Write(w, http.StatusNotFound, apierr.CodeSCIMGroupNotFound, "group not found")
			}
			return nil, false
		}
		out[i] = id
	}
	return out, true
}

func (s *Service) list(w http.ResponseWriter, r *http.Request) {
	out, err := s.Mappings(r.Context(), workspaceOf(r))
	if err != nil {
		fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(out)
}

type roleBody struct {
	Role *string `json:"role"`
}

func readRole(w http.ResponseWriter, r *http.Request) (string, bool) {
	var body roleBody
	if !apierr.ReadJSON(w, r, &body, 1<<10) {
		return "", false
	}
	if body.Role == nil {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "role is required")
		return "", false
	}
	return *body.Role, true
}

func (s *Service) setRole(w http.ResponseWriter, r *http.Request) {
	found, ok := ids(w, r, "group")
	if !ok {
		return
	}
	role, ok := readRole(w, r)
	if !ok {
		return
	}
	admin, _ := auth.UserFrom(r.Context())
	done(w, r, s.SetRole(r.Context(), workspaceOf(r), admin.ID, found[0], auth.Role(role)))
}

func (s *Service) clearRole(w http.ResponseWriter, r *http.Request) {
	found, ok := ids(w, r, "group")
	if !ok {
		return
	}
	admin, _ := auth.UserFrom(r.Context())
	done(w, r, s.ClearRole(r.Context(), workspaceOf(r), admin.ID, found[0]))
}

func (s *Service) setSpace(w http.ResponseWriter, r *http.Request) {
	found, ok := ids(w, r, "group", "space")
	if !ok {
		return
	}
	role, ok := readRole(w, r)
	if !ok {
		return
	}
	admin, _ := auth.UserFrom(r.Context())
	done(w, r, s.SetSpace(r.Context(), workspaceOf(r), admin.ID, found[0], found[1], access.Role(role)))
}

func (s *Service) clearSpace(w http.ResponseWriter, r *http.Request) {
	found, ok := ids(w, r, "group", "space")
	if !ok {
		return
	}
	admin, _ := auth.UserFrom(r.Context())
	done(w, r, s.ClearSpace(r.Context(), workspaceOf(r), admin.ID, found[0], found[1]))
}

func done(w http.ResponseWriter, r *http.Request, err error) {
	if err != nil {
		fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func fail(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, ErrNotFound):
		apierr.Write(w, http.StatusNotFound, apierr.CodeSCIMGroupNotFound, "group not found")
	case errors.Is(err, ErrSpaceNotFound):
		apierr.Write(w, http.StatusNotFound, apierr.CodeSpaceNotFound, "space not found")
	case errors.Is(err, ErrInvalid):
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "the role isn't valid for this mapping")
	case errors.Is(err, ErrNotAdmin):
		apierr.Write(w, http.StatusForbidden, apierr.CodeAdminOnly, "only a workspace admin can do this")
	case errors.Is(err, ErrLastAdmin):
		apierr.Write(w, http.StatusConflict, apierr.CodeSCIMLastAdmin, "the change would leave the workspace without an admin")
	case errors.Is(err, auth.ErrAccountDisabled):
		auth.WriteAccountDisabled(w)
	default:
		if r.Context().Err() == nil {
			slog.ErrorContext(r.Context(), "scim: group mapping", "err", err)
		}
		apierr.Internal(w)
	}
}
