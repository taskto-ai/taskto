package appwindows

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/appguide"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/desk"
	"taskto.ai/taskto/internal/live"
)

const (
	Kind         = "app_windows"
	EventOpen    = "open"
	EventCommand = "command"
	EventChanged = "settings"
)

var (
	ErrPath    = errors.New("appwindows: not a path of the app in this workspace")
	ErrCommand = errors.New("appwindows: not a command of the app")
)

type Service struct {
	hub      *live.Hub
	accounts *auth.Service
}

func New(hub *live.Hub, accounts *auth.Service) *Service {
	return &Service{hub: hub, accounts: accounts}
}

func topic(workspace, user int64) live.Topic {
	return live.Topic{Kind: Kind, WorkspaceID: workspace, ResourceID: user}
}

type OpenEvent struct {
	Path string `json:"path"`
}

type CommandEvent struct {
	ID string `json:"id"`
}

func (s *Service) Open(workspace, user int64, path string) (int, error) {
	if !desk.ValidRoute(workspace, path) {
		return 0, ErrPath
	}
	return s.send(workspace, user, EventOpen, OpenEvent{Path: path})
}

func (s *Service) Run(workspace, user int64, command string) (int, error) {
	known := false
	for _, c := range appguide.Commands() {
		known = known || c.Palette == command
	}
	if !known {
		return 0, ErrCommand
	}
	return s.send(workspace, user, EventCommand, CommandEvent{ID: command})
}

func (s *Service) Changed(workspace, user int64) (int, error) {
	return s.hub.Deliver(topic(workspace, user), EventChanged, nil)
}

func (s *Service) send(workspace, user int64, kind string, event any) (int, error) {
	data, err := json.Marshal(event)
	if err != nil {
		return 0, err
	}
	return s.hub.Deliver(topic(workspace, user), kind, data)
}

func (s *Service) Routes(mux *http.ServeMux) {
	mux.Handle("GET /api/workspaces/{workspace}/app-windows/live", s.accounts.RequireMember(http.HandlerFunc(s.handleLive)))
}

func (s *Service) handleLive(w http.ResponseWriter, r *http.Request) {
	u, _ := auth.UserFrom(r.Context())
	m, _ := auth.MembershipFrom(r.Context())
	s.hub.Serve(w, r, topic(m.WorkspaceID, u.ID), u.ID, func(ctx context.Context) error {
		standing, err := s.accounts.Standing(ctx, m.WorkspaceID, u.ID)
		if err != nil {
			return err
		}
		if !standing.Member {
			return apierr.New(http.StatusNotFound, apierr.CodeWorkspaceNotFound, "workspace not found")
		}
		return nil
	})
}
