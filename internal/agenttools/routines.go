package agenttools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"unicode/utf8"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/providers"
	"taskto.ai/taskto/internal/routines"
	"taskto.ai/taskto/internal/schedule"
)

type ModelReader func(ctx context.Context, agentConversation int64) (provider, modelID string, err error)

func (s *Service) SetModelReader(read ModelReader) { s.models.Store(&read) }

type routineEntry struct {
	OnceOn    string            `json:"once_on,omitempty"`
	EndDate   string            `json:"end_date,omitempty"`
	Ended     bool              `json:"ended,omitempty"`
	ID        int64             `json:"id"`
	Title     string            `json:"title"`
	Calendar  schedule.Calendar `json:"calendar"`
	Notify    string            `json:"notify"`
	Paused    bool              `json:"paused"`
	NextRunAt *string           `json:"next_run_at"`
}

func entryOf(r routines.Routine) routineEntry {
	return routineEntry{
		ID: r.ID, Title: r.Title, Calendar: r.Calendar, Notify: r.Notify, Paused: r.PausedAt != nil, NextRunAt: r.NextRunAt,
		OnceOn: r.OnceOn, EndDate: r.EndDate, Ended: r.Ended,
	}
}

type routineList struct {
	Routines []routineEntry `json:"routines"`
}

type routineProposal struct {
	Routine           routines.Routine `json:"routine"`
	NeedsConfirmation bool             `json:"needs_confirmation"`
	ConfirmIn         string           `json:"confirm_in,omitempty"`
}

type routineChange struct {
	OnceOn   *string            `json:"once_on,omitempty"`
	EndDate  *string            `json:"end_date,omitempty"`
	ID       int64              `json:"id"`
	Title    string             `json:"title"`
	Paused   bool               `json:"paused"`
	Version  int64              `json:"version"`
	Prompt   *string            `json:"prompt,omitempty"`
	Calendar *schedule.Calendar `json:"calendar,omitempty"`
	Notify   *string            `json:"notify,omitempty"`
}

func changeOf(r routines.Routine, p routines.Patch) routineChange {
	return routineChange{
		ID: r.ID, Title: r.Title, Paused: r.PausedAt != nil, Version: r.Version,
		Prompt: p.Prompt, OnceOn: p.OnceOn, EndDate: p.EndDate, Calendar: p.Calendar, Notify: p.Notify,
	}
}

func (s *Service) listRoutines(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	var a struct{}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	all, err := s.routineService(c).List(ctx, c.Workspace, c.User)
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

const runsOnAutomatic = "automatic"

const (
	chatModelUnread      = "unread"
	chatModelUnsupported = "unsupported"
)

func (s *Service) conversationModel(ctx context.Context, c *call) (routines.Model, error) {
	read := s.models.Load()
	if read == nil || c.Conversation == 0 {
		return routines.Model{}, nil
	}
	p, err := conversations.PrincipalOf(ctx, s.o.DB, c.Conversation)
	if err != nil {
		return routines.Model{}, err
	}
	provider, modelID, err := (*read)(ctx, p.AgentConversation)
	if err != nil {
		if ctx.Err() != nil {
			return routines.Model{}, ctx.Err()
		}
		slog.WarnContext(ctx, "agent tools: reading a conversation's model for a routine", "conversation", c.Conversation, "err", err)
		return routines.Model{}, chatModelRefusal(http.StatusServiceUnavailable, chatModelUnread, "this chat's model couldn't be read just now")
	}
	if provider == "" || modelID == "" {
		return routines.Model{}, nil
	}
	return routines.Model{Provider: provider, ModelID: modelID}, nil
}

func chatModelRefusal(status int, reason, why string) error {
	return apierr.New(status, apierr.CodeRoutineChatModel, why, apierr.Params{"reason": reason})
}

func (s *Service) propose(ctx context.Context, c *call, in routines.Input, runsOn string) (routines.Routine, error) {
	svc := s.routineService(c)
	switch {
	case runsOn == runsOnAutomatic:
		return svc.CreatePaused(ctx, c.Workspace, c.User, in)
	case routines.IsCodingAgent(runsOn):
		return svc.Propose(ctx, c.Workspace, c.User, routines.Proposal{Input: in, CLI: runsOn})
	case runsOn != "":
		return routines.Routine{}, invalidf("runs_on is automatic, claude or codex")
	}
	model, err := s.conversationModel(ctx, c)
	if err != nil {
		return routines.Routine{}, err
	}
	in.Model = model
	if cli, ok := strings.CutPrefix(model.Provider, providers.CLIProviderPrefix); ok && routines.IsCodingAgent(cli) {
		return svc.Propose(ctx, c.Workspace, c.User, routines.Proposal{Input: in, CLI: cli})
	}
	if routines.CheckModel(model, c.Workspace, c.User) != nil {
		return routines.Routine{}, chatModelRefusal(http.StatusConflict, chatModelUnsupported, "a routine can't run on this chat's model")
	}
	return svc.CreatePaused(ctx, c.Workspace, c.User, in)
}

const nothingSaved = ". Nothing was saved, and no other model was chosen instead. Tell the user why, and call this again only with a runs_on they agree to: claude, codex, or automatic for a model provider chosen when it runs"

func explainChoice(err error) error {
	var coded *apierr.Error
	if !errors.As(err, &coded) {
		return err
	}
	mark := string(coded.Code)
	switch coded.Code {
	case apierr.CodeRoutineCodingUnavailable:
		mark = fmt.Sprintf("%s:%v:%v", mark, coded.Params["cli"], coded.Params["reason"])
	case apierr.CodeRoutineChatModel:
		mark = fmt.Sprintf("%s:%v", mark, coded.Params["reason"])
	default:
		return err
	}
	return &Refusal{Status: coded.Status, Message: coded.Msg + nothingSaved + " [" + mark + "]", Code: coded.Code, Params: coded.Params}
}

const confirmInRoutines = "This chat shows no card for it. Tell the user to open Conversations, then Routines, and to review and turn on this routine there: nothing runs until they do."

func confirmWhere(c *call) string {
	if c.CLITurn || c.CLI || c.Token != "" {
		return confirmInRoutines
	}
	return ""
}

func (s *Service) proposeRoutine(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	var a struct {
		OnceOn   string             `json:"once_on"`
		EndDate  string             `json:"end_date"`
		Title    string             `json:"title"`
		Prompt   string             `json:"prompt"`
		Calendar *schedule.Calendar `json:"calendar"`
		Notify   string             `json:"notify"`
		RunsOn   string             `json:"runs_on"`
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
	r, err := s.propose(ctx, c, routines.Input{
		Title: a.Title, Prompt: a.Prompt, OnceOn: a.OnceOn, EndDate: a.EndDate, Calendar: cal, Notify: a.Notify,
	}, a.RunsOn)
	if err != nil {
		return nil, explainChoice(err)
	}
	return routineProposal{Routine: r, NeedsConfirmation: true, ConfirmIn: confirmWhere(c)}, nil
}

func (s *Service) updateRoutine(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	var a struct {
		OnceOn   *string            `json:"once_on"`
		EndDate  *string            `json:"end_date"`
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
	if a.Title == nil && a.Prompt == nil && a.Calendar == nil && a.OnceOn == nil && a.EndDate == nil && a.Notify == nil {
		return nil, invalidf("nothing to change: give a title, prompt, calendar, once_on, end_date or notify")
	}
	paused := true
	patch := routines.Patch{Title: a.Title, Prompt: a.Prompt, OnceOn: a.OnceOn, EndDate: a.EndDate, Notify: a.Notify, Paused: &paused}
	if a.Calendar != nil {
		cal, err := s.withZone(ctx, c, *a.Calendar)
		if err != nil {
			return nil, err
		}
		patch.Calendar = &cal
	}
	r, err := s.routineService(c).Update(ctx, c.Workspace, c.User, a.ID, patch)
	if err != nil {
		return nil, err
	}
	return struct {
		Routine           routineChange `json:"routine"`
		NeedsConfirmation bool          `json:"needs_confirmation"`
		ConfirmIn         string        `json:"confirm_in,omitempty"`
	}{changeOf(r, patch), true, confirmWhere(c)}, nil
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
	r, err := s.routineService(c).Update(ctx, c.Workspace, c.User, a.ID, routines.Patch{Paused: &paused})
	if err != nil {
		return nil, err
	}
	return struct {
		Routine routineChange `json:"routine"`
	}{changeOf(r, routines.Patch{})}, nil
}

func (s *Service) routineNotify(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	var a struct {
		Message *string `json:"message"`
	}
	if err := decode(args, &a); err != nil {
		return nil, err
	}
	if a.Message == nil || !utf8.ValidString(*a.Message) || utf8.RuneCountInString(*a.Message) > 500 || strings.ContainsRune(*a.Message, 0) {
		return nil, invalidf("message must be at most 500 characters")
	}
	if c.Conversation <= 0 || c.Token != "" {
		return nil, errNotFound
	}
	res, err := s.o.DB.ExecContext(ctx, `UPDATE routine_runs SET notify_requested = 1, note = ?
 WHERE state IN ('starting', 'running') AND EXISTS (
 SELECT 1 FROM routines r JOIN conversations c ON c.origin_routine_id = r.id
 JOIN memberships m ON m.workspace_id = r.workspace_id AND m.user_id = r.owner_id
 JOIN users u ON u.id = r.owner_id AND u.disabled_at IS NULL
 WHERE r.id = routine_runs.routine_id AND r.owner_id = ? AND r.workspace_id = ?
 AND c.trashed_at IS NULL AND c.id = ? AND c.owner_id = r.owner_id AND c.workspace_id = r.workspace_id AND c.origin_kind = 'routine'
 AND (c.origin = 'routine-run:' || routine_runs.id OR c.origin = 'routine-now:' || routine_runs.id))`, *a.Message, c.User, c.Workspace, c.Conversation)
	if err != nil {
		return nil, err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return nil, err
	}
	if n != 1 {
		return nil, errNotFound
	}
	return map[string]bool{"requested": true}, nil
}

func (s *Service) routineService(c *call) *routines.Service {
	if c.Assistant != nil {
		return s.o.Routines.WithWriteGuard(c.Assistant.RecheckTx)
	}
	return s.o.Routines
}

func (s *Service) requestRoutineAction(name string) tool {
	return func(ctx context.Context, c *call, args json.RawMessage) (any, error) {
		var req struct {
			ID int64 `json:"routine_id"`
		}
		if err := decode(args, &req); err != nil {
			return nil, err
		}
		if req.ID <= 0 {
			return nil, errInvalid("routine_id is required")
		}
		if s.o.Routines == nil {
			return nil, errInvalid("routines unavailable")
		}
		return s.o.Routines.RequestAction(ctx, c.Assistant.AssistantClient, name, req.ID)
	}
}
