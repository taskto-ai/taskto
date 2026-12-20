package agentpolicy

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
)

const maxBody = 512 << 10

type SpaceChoice struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Generation int64  `json:"generation"`
}

type SpaceChoices struct {
	Spaces []SpaceChoice `json:"spaces" apitypes:"nonnull"`
}

func (s *Service) Routes(mux *http.ServeMux, accounts *auth.Service, spaces *access.Checker) {
	const path = "/api/workspaces/{workspace}/agent-policy"
	mux.Handle("GET "+path+"/spaces", accounts.RequireAdmin(s.handleSpaces(spaces)))
	mux.Handle("GET "+path, accounts.RequireAdmin(http.HandlerFunc(s.handleGet)))
	mux.Handle("PUT "+path, accounts.RequireAdmin(http.HandlerFunc(s.handlePut)))
	mux.Handle("GET "+path+"/groups", accounts.RequireAdmin(http.HandlerFunc(s.handleGroups)))
	mux.Handle("PUT "+path+"/groups/{group}", accounts.RequireAdmin(http.HandlerFunc(s.handlePutGroup)))
	mux.Handle("DELETE "+path+"/groups/{group}", accounts.RequireAdmin(http.HandlerFunc(s.handleDeleteGroup)))
}

func caller(r *http.Request) (workspace, user int64) {
	u, _ := auth.UserFrom(r.Context())
	m, _ := auth.MembershipFrom(r.Context())
	return m.WorkspaceID, u.ID
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Service) handleGet(w http.ResponseWriter, r *http.Request) {
	workspace, _ := caller(r)
	p, err := s.Get(r.Context(), workspace)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Service) handleSpaces(spaces *access.Checker) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		workspace, admin := caller(r)
		all, err := spaces.Manageable(r.Context(), admin, workspace)
		if err != nil {
			fail(w, r, err)
			return
		}
		out := SpaceChoices{Spaces: []SpaceChoice{}}
		for _, sp := range all {
			if sp.Kind == access.Shared {
				out.Spaces = append(out.Spaces, SpaceChoice{ID: sp.ID, Name: sp.Name, Generation: sp.Generation})
			}
		}
		writeJSON(w, http.StatusOK, out)
	})
}

func (s *Service) handlePut(w http.ResponseWriter, r *http.Request) {
	workspace, admin := caller(r)
	var in Update
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	err := dec.Decode(&in)
	if err == nil {
		if _, err = dec.Token(); errors.Is(err, io.EOF) {
			err = nil
		} else {
			err = errors.New("trailing data")
		}
	}
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			apierr.Write(w, http.StatusRequestEntityTooLarge, apierr.CodeRequestTooLarge, "request is too large")
			return
		}
		apierr.Write(w, http.StatusBadRequest, apierr.CodeInvalidJSON, "invalid JSON body")
		return
	}
	p, _, err := s.Save(r.Context(), workspace, admin, in)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Service) handleGroups(w http.ResponseWriter, r *http.Request) {
	workspace, _ := caller(r)
	out, err := s.Groups(r.Context(), workspace)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func groupID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(r.PathValue("group"), 10, 64)
	if err != nil || id <= 0 {
		apierr.WriteError(w, ErrGroupNotFound)
		return 0, false
	}
	return id, true
}

func (s *Service) handlePutGroup(w http.ResponseWriter, r *http.Request) {
	workspace, admin := caller(r)
	group, ok := groupID(w, r)
	if !ok {
		return
	}
	var in GroupUpdate
	if !apierr.ReadJSON(w, r, &in, maxBody) {
		return
	}
	out, _, err := s.SetGroupModels(r.Context(), workspace, admin, group, in)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Service) handleDeleteGroup(w http.ResponseWriter, r *http.Request) {
	workspace, admin := caller(r)
	group, ok := groupID(w, r)
	if !ok {
		return
	}
	out, _, err := s.ClearGroupModels(r.Context(), workspace, admin, group)
	if err != nil {
		fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

func fail(w http.ResponseWriter, r *http.Request, err error) {
	var invalid *InvalidError
	var changed *ChangedError
	var api *apierr.Error
	switch {
	case errors.As(err, &invalid):
		apierr.WriteError(w, invalid.API())
	case errors.As(err, &changed):
		writeJSON(w, http.StatusConflict, Changed{Error: "the agent policy changed since you opened it", Code: string(apierr.CodeAgentPolicyChanged), Current: changed.Current})
	case errors.As(err, &api):
		apierr.WriteError(w, api)
	default:
		if r.Context().Err() == nil {
			slog.Error("agent policy: request failed", "method", r.Method, "path", r.URL.Path, "err", err)
		}
		apierr.Internal(w)
	}
}
