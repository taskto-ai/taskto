package integrations

import (
	"errors"
	"net/http"
	"strconv"

	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/oauthbrokerclient"
)

type ManagedConnectStart struct {
	Handoff string `json:"handoff"`
	URL     string `json:"url"`
}

type ManagedConnectResult struct {
	State string `json:"state"`
}

func (s *Service) managedActor(w http.ResponseWriter, r *http.Request, accounts *auth.Service) (connectActor, bool) {
	w.Header().Set("Cache-Control", "no-store")
	session, ok, err := accounts.SessionID(r)
	if err != nil {
		serverError(w, r, err)
		return connectActor{}, false
	}
	if !ok {
		fail(w, r, errOAuthState)
		return connectActor{}, false
	}
	id, err := strconv.ParseInt(r.PathValue("integration"), 10, 64)
	if err != nil {
		fail(w, r, errNotFound)
		return connectActor{}, false
	}
	return connectActor{workspace: workspaceOf(r), integration: id, user: actorOf(r), session: session}, true
}

func (s *Service) startManagedConnection(w http.ResponseWriter, r *http.Request, accounts *auth.Service) {
	actor, ok := s.managedActor(w, r, accounts)
	if !ok {
		return
	}
	handoff, consent, err := s.managedPending.start(r.Context(), s, s.managedBroker, actor)
	if err != nil {
		managedFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, ManagedConnectStart{Handoff: handoff, URL: consent})
}

func (s *Service) finishManagedConnection(w http.ResponseWriter, r *http.Request, accounts *auth.Service) {
	actor, ok := s.managedActor(w, r, accounts)
	if !ok {
		return
	}
	err := s.managedPending.complete(r.Context(), s, s.managedBroker, r.PathValue("handoff"), actor)
	if errors.Is(err, oauthbrokerclient.ErrPending) {
		writeJSON(w, http.StatusAccepted, ManagedConnectResult{State: "pending"})
		return
	}
	if err != nil {
		managedFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, ManagedConnectResult{State: "connected"})
}

func managedFail(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, oauthbrokerclient.ErrExpired):
		fail(w, r, errOAuthState)
	case errors.Is(err, oauthbrokerclient.ErrAuthorizationFailed):
		fail(w, r, errOAuthRefused)
	case credentialProblem(err):
		fail(w, r, errManagedCredential)
	case errors.Is(err, oauthbrokerclient.ErrUnavailable):
		fail(w, r, errConnectionUnreachable)
	default:
		fail(w, r, err)
	}
}
