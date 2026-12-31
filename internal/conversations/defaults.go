package conversations

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentprofiles"
	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/chatprefs"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/providers"
)

const (
	defaultsAll   = "all"
	defaultsModel = "model"

	noteAgentUnavailable     = "agent_unavailable"
	noteModelUnavailable     = "model_unavailable"
	noteModelDenied          = "model_denied"
	noteModelUnreadable      = "model_unreadable"
	notePermissionDenied     = "permission_denied"
	notePermissionUnreadable = "permission_unreadable"
)

type EffectiveChatDefaults struct {
	AgentID     *int64           `json:"agent_id"`
	Model       *chatprefs.Model `json:"model"`
	Effort      *string          `json:"effort"`
	Permissions string           `json:"cli_permissions"`
	Notes       []string         `json:"notes" apitypes:"nonnull"`
}

type ChatPreferences struct {
	chatprefs.Preferences
	Effective EffectiveChatDefaults `json:"effective"`
}

type newConversation struct {
	workspace, user, agentID int64
	title, effort            string
	profile                  int64
	profileIsDefault         bool
	defaultPermission        bool
	memory                   bool
	notes                    []string
}

func encodeNotes(notes []string) (*string, error) {
	if len(notes) == 0 {
		return nil, nil
	}
	raw, err := json.Marshal(notes)
	if err != nil {
		return nil, err
	}
	text := string(raw)
	return &text, nil
}

func (s *Service) runnableChoice(ctx context.Context, workspace, user int64, provider, model string) (providers.Choice, bool, error) {
	if s.models == nil {
		return providers.Choice{}, false, nil
	}
	choices, err := s.models(ctx, Principal{Workspace: workspace, User: user}, func(c providers.Choice) bool { return c.Provider == provider })
	if err != nil {
		return providers.Choice{}, false, err
	}
	i := slices.IndexFunc(choices, func(c providers.Choice) bool { return c.Provider == provider && c.Has(model) })
	if i < 0 {
		return providers.Choice{}, false, nil
	}
	return choices[i], true, nil
}

func (s *Service) whyNotPreferred(ctx context.Context, workspace, user int64, m chatprefs.Model) (string, error) {
	if providers.IsComputer(m.Provider) || !providers.Usable(m.Provider, user, workspace) {
		return noteModelUnavailable, nil
	}
	choice, found, err := s.runnableChoice(ctx, workspace, user, m.Provider, m.ModelID)
	if err != nil {
		return "", err
	}
	if !found {
		return noteModelUnavailable, nil
	}
	err = s.checkModel(ctx, user, workspace, agentrt.ModelRef{Provider: m.Provider, ModelID: m.ModelID})
	if isPolicyDenied(err) {
		return noteModelDenied, nil
	}
	if err != nil || s.modelFilter == nil {
		return "", err
	}
	kept, err := s.modelFilter(ctx, workspace, user, []providers.Choice{choice})
	if err != nil {
		return "", err
	}
	if !slices.ContainsFunc(kept, func(c providers.Choice) bool { return c.Has(m.ModelID) }) {
		return noteModelDenied, nil
	}
	return "", nil
}

func (s *Service) preferredModel(ctx context.Context, workspace, user int64, preferred *chatprefs.Model) (agentrt.ModelRef, []string, error) {
	var notes []string
	if preferred != nil {
		note, err := s.whyNotPreferred(ctx, workspace, user, *preferred)
		if err != nil {
			return agentrt.ModelRef{}, nil, err
		}
		if note == "" {
			return agentrt.ModelRef{Provider: preferred.Provider, ModelID: preferred.ModelID}, nil, nil
		}
		notes = append(notes, note)
	}
	model, err := s.defaultModel(ctx, workspace, user)
	return model, notes, err
}

func (s *Service) effortOn(ctx context.Context, workspace, user int64, model agentrt.ModelRef, effort string) (string, error) {
	if effort == "" || effort == "default" || model.Provider == "" {
		return "", nil
	}
	if cli, ok := strings.CutPrefix(model.Provider, providers.CLIProviderPrefix); ok {
		if cliworker.CLI(cli).SupportsEffort() {
			return effort, nil
		}
		return "", nil
	}
	choice, found, err := s.runnableChoice(ctx, workspace, user, model.Provider, model.ModelID)
	if err != nil || !found {
		return "", err
	}
	if slices.ContainsFunc(choice.Models, func(m providers.ModelChoice) bool { return m.ID == model.ModelID && m.Effort }) {
		return effort, nil
	}
	return "", nil
}

func (s *Service) permissionIn(ctx context.Context, tx *sql.Tx, workspace int64, preferred string) (permission, note string) {
	if preferred != agentpolicy.PermissionsAllowAll {
		return agentpolicy.PermissionsAsk, ""
	}
	allowed, err := s.allowAllIn(ctx, tx, workspace)
	switch {
	case err != nil:
		slog.WarnContext(ctx, "conversations: the agent policy can't be read, so a new conversation asks", "workspace", workspace, "err", err)
		return agentpolicy.PermissionsAsk, notePermissionUnreadable
	case !allowed.Allowed:
		return agentpolicy.PermissionsAsk, notePermissionDenied
	}
	return agentpolicy.PermissionsAllowAll, ""
}

func (s *Service) allowAllIn(ctx context.Context, tx *sql.Tx, workspace int64) (agentpolicy.Decision, error) {
	if s.policy == nil {
		return agentpolicy.Decision{}, agentpolicy.ErrNoPolicy
	}
	return agentpolicy.On(s.policy, tx).Admit(ctx, agentpolicy.Request{Workspace: workspace, Kind: agentpolicy.KindAllowAll})
}

func (s *Service) handleCreate(w http.ResponseWriter, r *http.Request) {
	var req struct {
		AgentID       *int64    `json:"agent_id"`
		StandardAgent bool      `json:"standard_agent"`
		Title         string    `json:"title"`
		Model         *modelRef `json:"model"`
		Effort        *string   `json:"effort"`
		Permissions   *string   `json:"cli_permissions"`
		Defaults      string    `json:"defaults"`
	}
	if !apierr.ReadJSON(w, r, &req, maxBody) {
		return
	}
	title, ok := validTitle(w, req.Title)
	if !ok {
		return
	}
	refusal := ""
	switch {
	case req.Defaults != "" && req.Defaults != defaultsAll && req.Defaults != defaultsModel:
		refusal = `defaults must be "all" or "model"`
	case req.StandardAgent && req.AgentID != nil:
		refusal = "send agent_id or standard_agent, not both"
	case req.Effort != nil && !validEffort(*req.Effort):
		refusal = `effort must be "low", "medium", "high" or "default"`
	case req.Permissions != nil && *req.Permissions != agentpolicy.PermissionsAsk:
		refusal = `cli_permissions can only be "ask" here: change the conversation to allow everything`
	}
	if refusal != "" {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, refusal)
		return
	}
	user, workspace := caller(r)
	prefs := chatprefs.Defaults()
	if req.Defaults != "" {
		var err error
		if prefs, _, err = chatprefs.Load(r.Context(), s.db, workspace, user); err != nil {
			serverError(w, r, err)
			return
		}
	}
	fresh := newConversation{workspace: workspace, user: user, title: title,
		defaultPermission: req.Defaults == defaultsAll && req.Permissions == nil, memory: req.Defaults == defaultsAll}
	switch {
	case req.AgentID != nil:
		fresh.profile = *req.AgentID
		if err := agentprofiles.CheckSelection(r.Context(), s.db, workspace, user, fresh.profile); err != nil {
			preferenceError(w, r, err)
			return
		}
	case req.Defaults == defaultsAll && !req.StandardAgent && prefs.AgentID != nil:
		fresh.profile, fresh.profileIsDefault = *prefs.AgentID, true
	}
	var model agentrt.ModelRef
	var err error
	if req.Model != nil {
		if model, ok = s.userModel(w, r, *req.Model); !ok {
			return
		}
	} else if model, fresh.notes, err = s.preferredModel(r.Context(), workspace, user, prefs.Model); err != nil {
		writeModelRefusal(w, r, err)
		return
	}
	wanted := req.Effort
	if wanted == nil {
		wanted = prefs.Effort
	}
	if wanted != nil {
		if fresh.effort, err = s.effortOn(r.Context(), workspace, user, model, *wanted); err != nil {
			serverError(w, r, err)
			return
		}
	}
	rt, ok := s.runtime(w, r)
	if !ok {
		return
	}
	if fresh.agentID, err = rt.CreateConversationOn(r.Context(), model); err != nil {
		agentError(w, r, err)
		return
	}
	ctx := context.WithoutCancel(r.Context())
	c, err := s.insert(ctx, fresh)
	if errors.Is(err, agentprofiles.ErrNotFound) {
		s.purgeUnowned(ctx, rt, fresh.agentID)
		apierr.WriteError(w, agentprofiles.ErrNotFound)
		return
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "conversations: recording a new conversation failed; the agent runtime's conversation is left unowned",
			"agent_conversation", fresh.agentID, "workspace", workspace, "by", user, "err", err)
		serverError(w, r, err)
		return
	}
	s.modelChosen(ctx, c.ID, user, model)
	slog.InfoContext(r.Context(), "conversation created", "conversation", c.ID, "workspace", workspace, "by", user)
	writeJSON(w, http.StatusCreated, c)
}

func (s *Service) insert(ctx context.Context, n newConversation) (Conversation, error) {
	cited, err := s.citesPrivateFiles(ctx, n.workspace, n.user, n.title)
	if err != nil {
		return Conversation{}, err
	}
	var id int64
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		permission := agentpolicy.PermissionsAsk
		if n.defaultPermission {
			prefs, _, err := chatprefs.Load(ctx, tx, n.workspace, n.user)
			if err != nil {
				return err
			}
			var note string
			if permission, note = s.permissionIn(ctx, tx, n.workspace, prefs.Permissions); note != "" {
				n.notes = append(n.notes, note)
			}
		}
		if n.profileIsDefault {
			err := agentprofiles.CheckSelectionTx(ctx, tx, n.workspace, n.user, n.profile)
			if errors.Is(err, agentprofiles.ErrNotFound) {
				n.profile, n.notes = 0, append(n.notes, noteAgentUnavailable)
			} else if err != nil {
				return err
			}
		}
		notes, err := encodeNotes(n.notes)
		if err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `INSERT INTO conversations (id, workspace_id, owner_id, agent_id, title, usage_mark, effort, cli_permissions, start_notes, memory_ok, private_reads)
			VALUES ((SELECT id FROM next_conversation), ?, ?, ?, ?, 0, nullif(?, ''), ?, ?, ?, 0) RETURNING id`,
			n.workspace, n.user, n.agentID, n.title, n.effort, permission, notes, n.memory).Scan(&id); err != nil {
			return err
		}
		if err := markCited(ctx, tx, id, cited); err != nil {
			return err
		}
		if n.profile != 0 {
			if err := agentprofiles.Capture(ctx, tx, n.workspace, n.user, id, n.profile); err != nil {
				return err
			}
		}
		if permission != agentpolicy.PermissionsAllowAll {
			return nil
		}
		return audit.Record(ctx, tx, audit.Event{Workspace: n.workspace, Action: audit.ConversationPermissionsChanged,
			TargetType: audit.TargetUser, Target: n.user, Conversation: id, Details: audit.Details{"permissions": permission}})
	})
	if err != nil {
		return Conversation{}, err
	}
	return s.reach(ctx, n.workspace, n.user, id)
}

func (s *Service) ChatPreferences(ctx context.Context, workspace, user int64) (ChatPreferences, error) {
	out := ChatPreferences{Effective: EffectiveChatDefaults{Notes: []string{}}}
	err := s.inReadTx(ctx, func(tx *sql.Tx) error {
		var err error
		if out.Preferences, _, err = chatprefs.Load(ctx, tx, workspace, user); err != nil {
			return err
		}
		if out.AgentID != nil {
			switch err := agentprofiles.CheckSelectionTx(ctx, tx, workspace, user, *out.AgentID); {
			case errors.Is(err, agentprofiles.ErrNotFound):
				out.Effective.Notes = append(out.Effective.Notes, noteAgentUnavailable)
			case err != nil:
				return err
			default:
				out.Effective.AgentID = out.AgentID
			}
		}
		var note string
		if out.Effective.Permissions, note = s.permissionIn(ctx, tx, workspace, out.Permissions); note != "" {
			out.Effective.Notes = append(out.Effective.Notes, note)
		}
		return nil
	})
	if err != nil {
		return ChatPreferences{}, err
	}
	model, effort, notes, err := s.effectiveModel(ctx, workspace, user, out.Preferences)
	if err != nil {
		slog.WarnContext(ctx, "conversations: the models can't be read, so the chat preferences are shown without one", "workspace", workspace, "err", err)
		model, effort, notes = nil, nil, []string{noteModelUnreadable}
	}
	out.Effective.Model, out.Effective.Effort = model, effort
	out.Effective.Notes = append(out.Effective.Notes, notes...)
	return out, nil
}

func (s *Service) effectiveModel(ctx context.Context, workspace, user int64, prefs chatprefs.Preferences) (model *chatprefs.Model, effort *string, notes []string, err error) {
	if prefs.Model != nil {
		note, err := s.whyNotPreferred(ctx, workspace, user, *prefs.Model)
		if err != nil {
			return nil, nil, nil, err
		}
		if note == "" {
			model = prefs.Model
		} else {
			notes = append(notes, note)
		}
	}
	if model == nil {
		_, permitted, err := s.readCatalogDefaults(ctx, workspace, user)
		switch {
		case isPolicyDenied(err):
			if !slices.Contains(notes, noteModelDenied) {
				notes = append(notes, noteModelDenied)
			}
		case err != nil:
			return nil, nil, nil, err
		case permitted != nil:
			model = &chatprefs.Model{Provider: permitted.Provider, ModelID: permitted.ModelID}
		}
	}
	if prefs.Effort == nil || model == nil {
		return model, nil, notes, nil
	}
	kept, err := s.effortOn(ctx, workspace, user, agentrt.ModelRef{Provider: model.Provider, ModelID: model.ModelID}, *prefs.Effort)
	if err != nil {
		return nil, nil, nil, err
	}
	if kept != "" {
		effort = &kept
	}
	return model, effort, notes, nil
}

func (s *Service) inReadTx(ctx context.Context, read func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	return read(tx)
}

func (s *Service) handleChatPreferences(w http.ResponseWriter, r *http.Request) {
	user, workspace := caller(r)
	out, err := s.ChatPreferences(r.Context(), workspace, user)
	if err != nil {
		serverError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

var (
	errNoMembership    = apierr.New(http.StatusNotFound, apierr.CodeWorkspaceNotFound, "workspace not found")
	errModelNotRunning = apierr.New(http.StatusConflict, apierr.CodeModelUnavailable, "that model can't be used now: connect its account or choose another")
)

type allowAllDenied struct{ reason agentpolicy.Reason }

func (allowAllDenied) Error() string { return "the agent policy doesn't let anyone allow everything" }

func preferenceError(w http.ResponseWriter, r *http.Request, err error) {
	var known *apierr.Error
	switch {
	case errors.As(err, &known):
		apierr.WriteError(w, known)
	case errors.Is(err, chatprefs.ErrInvalid):
		apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "a chat preference has a value that isn't allowed")
	default:
		serverError(w, r, err)
	}
}

func (s *Service) CheckDefaultModel(ctx context.Context, workspace, user int64, m chatprefs.Model) error {
	err := s.checkDefaultModel(ctx, workspace, user, m)
	if refusal := definiteRefusal(err); refusal != nil {
		return refusal
	}
	return err
}

func (s *Service) checkDefaultModel(ctx context.Context, workspace, user int64, m chatprefs.Model) error {
	if providers.IsComputer(m.Provider) {
		return errModelNotRunning
	}
	if err := s.usableModel(ctx, user, workspace, m.Provider, m.ModelID); err != nil {
		return err
	}
	if err := s.admitTurnModel(ctx, Principal{Workspace: workspace, User: user}, agentrt.ModelRef{Provider: m.Provider, ModelID: m.ModelID}); err != nil {
		return err
	}
	_, found, err := s.runnableChoice(ctx, workspace, user, m.Provider, m.ModelID)
	if err == nil && !found {
		return errModelNotRunning
	}
	return err
}

func (s *Service) saveChatPreferences(a *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			chatprefs.Change
			Permissions chatprefs.Field[string] `json:"cli_permissions"`
		}
		if !apierr.ReadJSON(w, r, &req, maxBody) {
			return
		}
		if req.Empty() && !req.Permissions.Sent {
			apierr.Write(w, http.StatusBadRequest, apierr.CodeBadRequest, "nothing to change: send agent_id, model, effort, agent_activity or cli_permissions")
			return
		}
		if err := req.Check(); err != nil {
			preferenceError(w, r, err)
			return
		}
		user, workspace := caller(r)
		if m := req.Model.Value; m != nil {
			if err := s.CheckDefaultModel(r.Context(), workspace, user, *m); err != nil {
				preferenceError(w, r, err)
				return
			}
		}
		done, err := a.InSession(w, r, func(ctx context.Context, tx *sql.Tx, _ int64) error {
			if _, member, err := auth.MemberRole(ctx, tx, workspace, user); err != nil {
				return err
			} else if !member {
				return errNoMembership
			}
			if err := chatprefs.Save(ctx, tx, workspace, user, req.Change); err != nil {
				return err
			}
			if !req.Permissions.Sent {
				return nil
			}
			return s.setDefaultPermission(ctx, tx, workspace, user, req.Permissions.Value)
		})
		var denied allowAllDenied
		if errors.As(err, &denied) {
			agentpolicy.Refused(r.Context(), s.policy, workspace, user, denied.reason)
			apierr.Write(w, http.StatusForbidden, apierr.CodeAgentAllowAllDenied, "this workspace's agent policy doesn't let anyone allow everything in a conversation")
			return
		}
		if err != nil {
			preferenceError(w, r, err)
			return
		}
		if done {
			s.handleChatPreferences(w, r)
		}
	}
}

func (s *Service) setDefaultPermission(ctx context.Context, tx *sql.Tx, workspace, user int64, chosen *string) error {
	permission := agentpolicy.PermissionsAsk
	if chosen != nil {
		permission = *chosen
	}
	if permission == agentpolicy.PermissionsAllowAll {
		d, err := s.allowAllIn(ctx, tx, workspace)
		if err != nil {
			return err
		}
		if !d.Allowed {
			return allowAllDenied{d.Reason}
		}
	}
	changed, err := chatprefs.SetPermission(ctx, tx, workspace, user, permission)
	if err != nil || !changed {
		return err
	}
	return audit.Record(ctx, tx, audit.Event{Workspace: workspace, Actor: user, Action: audit.ChatDefaultPermissionChanged,
		TargetType: audit.TargetUser, Target: user, Details: audit.Details{"permissions": permission}})
}
