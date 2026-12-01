package agenttools

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"

	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/providers"
	"taskto.ai/taskto/internal/routines"
	"taskto.ai/taskto/internal/schedule"
)

type ModelReader func(ctx context.Context, agentConversation int64) (provider, modelID string, err error)

func (s *Service) SetModelReader(read ModelReader) { s.models.Store(&read) }

type routineEntry struct {
	ID        int64             `json:"id"`
	Title     string            `json:"title"`
	Calendar  schedule.Calendar `json:"calendar"`
	Notify    string            `json:"notify"`
	Paused    bool              `json:"paused"`
	NextRunAt *string           `json:"next_run_at"`
}

func entryOf(r routines.Routine) routineEntry {
	return routineEntry{ID: r.ID, Title: r.Title, Calendar: r.Calendar, Notify: r.Notify, Paused: r.PausedAt != nil, NextRunAt: r.NextRunAt}
}

type routineList struct {
	Routines []routineEntry `json:"routines"`
}

type routineProposal struct {
	Routine           routines.Routine `json:"routine"`
	NeedsConfirmation bool             `json:"needs_confirmation"`
}

func (s *Service) listRoutines(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	var a struct{}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	all, err := s.o.Routines.List(ctx, c.Workspace, c.User)
	if err != nil {
		return nil, err
	}
	out := routineList{Routines: make([]routineEntry, 0, len(all))}
	for _, r := range all {
		out.Routines = append(out.Routines, entryOf(r))
	}
	return out, nil
}

func (s *Service) withZone(ctx context.Context, c *call, cal schedule.Calendar) (schedule.Calendar, error) {
	if strings.TrimSpace(cal.Zone) != "" {
		return cal, nil
	}
	zone, err := auth.UserTimeZone(ctx, s.o.DB, c.User)
	if err != nil {
		return cal, err
	}
	if zone == "" {
		zone = "UTC"
	}
	cal.Zone = zone
	return cal, nil
}

func (s *Service) conversationModel(ctx context.Context, c *call) routines.Model {
	read := s.models.Load()
	if read == nil || c.Conversation == 0 {
		return routines.Model{}
	}
	p, err := conversations.PrincipalOf(ctx, s.o.DB, c.Conversation)
	if err != nil {
		return routines.Model{}
	}
	provider, modelID, err := (*read)(ctx, p.AgentConversation)
	if err != nil {
		slog.WarnContext(ctx, "agent tools: reading a conversation's model for a routine", "conversation", c.Conversation, "err", err)
		return routines.Model{}
	}
	if provider == "" || modelID == "" || strings.HasPrefix(provider, providers.CLIProviderPrefix) || !providers.Usable(provider, c.User, c.Workspace) {
		return routines.Model{}
	}
	return routines.Model{Provider: provider, ModelID: modelID}
}

func (s *Service) proposeRoutine(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	var a struct {
		Title    string             `json:"title"`
		Prompt   string             `json:"prompt"`
		Calendar *schedule.Calendar `json:"calendar"`
		Notify   string             `json:"notify"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if a.Calendar == nil {
		return nil, invalidf("calendar is required: days and at (or every_minutes)")
	}
	cal, err := s.withZone(ctx, c, *a.Calendar)
	if err != nil {
		return nil, err
	}
	r, err := s.o.Routines.CreatePaused(ctx, c.Workspace, c.User, routines.Input{
		Title: a.Title, Prompt: a.Prompt, Calendar: cal, Model: s.conversationModel(ctx, c), Notify: a.Notify,
	})
	if err != nil {
		return nil, err
	}
	return routineProposal{Routine: r, NeedsConfirmation: true}, nil
}

func (s *Service) updateRoutine(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	var a struct {
		ID       int64              `json:"routine_id"`
		Title    *string            `json:"title"`
		Prompt   *string            `json:"prompt"`
		Calendar *schedule.Calendar `json:"calendar"`
		Notify   *string            `json:"notify"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if a.ID <= 0 {
		return nil, invalidf("routine_id is required: a routine's id from list_routines")
	}
	if a.Title == nil && a.Prompt == nil && a.Calendar == nil && a.Notify == nil {
		return nil, invalidf("nothing to change: give a title, prompt, calendar or notify")
	}
	paused := true
	patch := routines.Patch{Title: a.Title, Prompt: a.Prompt, Notify: a.Notify, Paused: &paused}
	if a.Calendar != nil {
		cal, err := s.withZone(ctx, c, *a.Calendar)
		if err != nil {
			return nil, err
		}
		patch.Calendar = &cal
	}
	r, err := s.o.Routines.Update(ctx, c.Workspace, c.User, a.ID, patch)
	if err != nil {
		return nil, err
	}
	return routineProposal{Routine: r, NeedsConfirmation: true}, nil
}

func (s *Service) pauseRoutine(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	var a struct {
		ID int64 `json:"routine_id"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if a.ID <= 0 {
		return nil, invalidf("routine_id is required: a routine's id from list_routines")
	}
	paused := true
	r, err := s.o.Routines.Update(ctx, c.Workspace, c.User, a.ID, routines.Patch{Paused: &paused})
	if err != nil {
		return nil, err
	}
	return struct {
		Routine routineEntry `json:"routine"`
	}{entryOf(r)}, nil
}
