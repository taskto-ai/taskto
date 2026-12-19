package auth

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"taskto.ai/taskto/internal/apierr"
)

func (s *Service) organizationRoutes(mux *http.ServeMux) {
	const base = "/api/workspaces/{workspace}/organization"
	mux.Handle("GET "+base, s.RequireOperator(http.HandlerFunc(s.handleOrganization)))
	mux.Handle("POST "+base, s.RequireOperator(http.HandlerFunc(s.handleCreateOrganization)))
	mux.Handle("PATCH "+base+"/defaults", s.RequireOperator(http.HandlerFunc(s.handleChangeOrganizationDefaults)))
	mux.Handle("PUT "+base+"/workspaces/{target}", s.RequireOperator(http.HandlerFunc(s.handleAddOrganizationWorkspace)))
	mux.Handle("DELETE "+base+"/workspaces/{target}", s.RequireOperator(http.HandlerFunc(s.handleRemoveOrganizationWorkspace)))
	mux.Handle("POST "+base+"/admins", s.RequireOperator(http.HandlerFunc(s.handleGrantOrganizationAdmin)))
	mux.Handle("DELETE "+base+"/admins/{user}", s.RequireOperator(http.HandlerFunc(s.handleRemoveOrganizationAdmin)))
}

func (s *Service) failOrganization(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, errNoOrganization):
		apierr.Write(w, http.StatusNotFound, apierr.CodeOrganizationNotFound, err.Error())
	case errors.Is(err, errOrganizationExists):
		apierr.Write(w, http.StatusConflict, apierr.CodeOrganizationExists, err.Error())
	case errors.Is(err, errNoWorkspace):
		apierr.Write(w, http.StatusNotFound, apierr.CodeWorkspaceNotFound, err.Error())
	case errors.Is(err, errNoCandidate):
		apierr.Write(w, http.StatusNotFound, apierr.CodeMemberNotFound, err.Error())
	case errors.Is(err, errNotOperator):
		apierr.Write(w, http.StatusForbidden, apierr.CodeOperatorOnly, err.Error())
	default:
		s.fail(w, r, err)
	}
}

func (s *Service) handleOrganization(w http.ResponseWriter, r *http.Request) {
	state, err := s.organizationState(r.Context())
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, state)
}

func (s *Service) handleCreateOrganization(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Name string `json:"name"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	name := strings.TrimSpace(req.Name)
	if !validName(name) {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeOrganizationName,
			fmt.Sprintf("an organization name of 1 to %d characters is required", maxNameLen), apierr.Params{"max": maxNameLen})
		return
	}
	if err := s.createOrganization(r.Context(), name); err != nil {
		s.failOrganization(w, r, err)
		return
	}
	state, err := s.organizationState(r.Context())
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, state)
}

func (s *Service) handleAddOrganizationWorkspace(w http.ResponseWriter, r *http.Request) {
	s.setOrganizationWorkspace(w, r, true)
}

func (s *Service) handleRemoveOrganizationWorkspace(w http.ResponseWriter, r *http.Request) {
	s.setOrganizationWorkspace(w, r, false)
}

func (s *Service) setOrganizationWorkspace(w http.ResponseWriter, r *http.Request, in bool) {
	target, ok := pathID(w, r, "target", apierr.CodeWorkspaceNotFound, "workspace not found")
	if !ok {
		return
	}
	if err := s.setWorkspaceInOrganization(r.Context(), target, in); err != nil {
		s.failOrganization(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleGrantOrganizationAdmin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email string `json:"email"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	email, ok := normalizeEmail(req.Email)
	if !ok {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeEmailInvalid, "a valid email address is required")
		return
	}
	admin, granted, err := s.grantOrganizationAdmin(r.Context(), email)
	if err != nil {
		s.failOrganization(w, r, err)
		return
	}
	status := http.StatusOK
	if granted {
		status = http.StatusCreated
	}
	writeJSON(w, status, admin)
}

func (s *Service) handleRemoveOrganizationAdmin(w http.ResponseWriter, r *http.Request) {
	userID, ok := pathID(w, r, "user", apierr.CodeMemberNotFound, "member not found")
	if !ok {
		return
	}
	if err := s.removeOrganizationAdmin(r.Context(), userID); err != nil {
		s.failOrganization(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) handleChangeOrganizationDefaults(w http.ResponseWriter, r *http.Request) {
	var req OrganizationDefaultsChange
	if !readJSON(w, r, &req) {
		return
	}
	if field := req.invalidField(); field != "" || req.empty() {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeOrganizationDefaults,
			"the organization's defaults are a storage quota in bytes, 0 for none, and a workspace creation mode of anyone, admins or off",
			apierr.Params{"field": field})
		return
	}
	if err := s.changeOrganizationDefaults(r.Context(), req); err != nil {
		s.failOrganization(w, r, err)
		return
	}
	state, err := s.organizationState(r.Context())
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, state)
}
