package chatprefs

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentprofiles"
	"taskto.ai/taskto/internal/audit"
)

const (
	ActivityCollapsed    = "collapsed"
	ActivityWhileWorking = "while_working"
	ActivityHidden       = "hidden"

	maxModelRef = 256
)

var ErrInvalid = errors.New("chatprefs: invalid preference")

type Model struct {
	Provider string `json:"provider"`
	ModelID  string `json:"model_id"`
}

type Preferences struct {
	AgentID       *int64  `json:"agent_id"`
	Model         *Model  `json:"model"`
	Effort        *string `json:"effort"`
	AgentActivity string  `json:"agent_activity"`
	Permissions   string  `json:"cli_permissions"`
}

func Defaults() Preferences {
	return Preferences{AgentActivity: ActivityCollapsed, Permissions: agentpolicy.PermissionsAsk}
}

type Field[T any] struct {
	Sent  bool
	Value *T
}

func (f *Field[T]) UnmarshalJSON(raw []byte) error {
	f.Sent, f.Value = true, nil
	if bytes.Equal(raw, []byte("null")) {
		return nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var v T
	if err := dec.Decode(&v); err != nil {
		return err
	}
	f.Value = &v
	return nil
}

type Change struct {
	AgentID       Field[int64]  `json:"agent_id"`
	Model         Field[Model]  `json:"model"`
	Effort        Field[string] `json:"effort"`
	AgentActivity Field[string] `json:"agent_activity"`
}

func (c Change) Empty() bool {
	return !c.AgentID.Sent && !c.Model.Sent && !c.Effort.Sent && !c.AgentActivity.Sent
}

func (c Change) Check() error {
	if m := c.Model.Value; m != nil && (m.Provider == "" || m.ModelID == "" || len(m.Provider) > maxModelRef || len(m.ModelID) > maxModelRef) {
		return ErrInvalid
	}
	if e := c.Effort.Value; e != nil && *e != "low" && *e != "medium" && *e != "high" {
		return ErrInvalid
	}
	if a := c.AgentActivity.Value; a != nil && *a != ActivityCollapsed && *a != ActivityWhileWorking && *a != ActivityHidden {
		return ErrInvalid
	}
	return nil
}

type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func Load(ctx context.Context, q querier, workspace, user int64) (prefs Preferences, saved bool, err error) {
	p := Defaults()
	var provider, model sql.NullString
	err = q.QueryRowContext(ctx, `SELECT agent_profile_id, provider, model_id, effort, agent_activity, cli_permissions
		FROM chat_preferences WHERE workspace_id = ? AND user_id = ?`, workspace, user).
		Scan(&p.AgentID, &provider, &model, &p.Effort, &p.AgentActivity, &p.Permissions)
	if errors.Is(err, sql.ErrNoRows) {
		return Defaults(), false, nil
	}
	if err != nil {
		return Preferences{}, false, err
	}
	if provider.Valid {
		p.Model = &Model{Provider: provider.String, ModelID: model.String}
	}
	return p, true, nil
}

func Save(ctx context.Context, tx *sql.Tx, workspace, user int64, c Change) error {
	if err := c.Check(); err != nil {
		return err
	}
	if c.Empty() {
		return nil
	}
	if id := c.AgentID.Value; id != nil {
		if err := agentprofiles.CheckSelectionTx(ctx, tx, workspace, user, *id); err != nil {
			return err
		}
	}
	p, _, err := Load(ctx, tx, workspace, user)
	if err != nil {
		return err
	}
	before := p
	if c.AgentID.Sent {
		p.AgentID = c.AgentID.Value
	}
	if c.Model.Sent {
		p.Model = c.Model.Value
	}
	if c.Effort.Sent {
		p.Effort = c.Effort.Value
	}
	if c.AgentActivity.Sent {
		p.AgentActivity = ActivityCollapsed
		if c.AgentActivity.Value != nil {
			p.AgentActivity = *c.AgentActivity.Value
		}
	}
	var provider, model *string
	if p.Model != nil {
		provider, model = &p.Model.Provider, &p.Model.ModelID
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO chat_preferences (workspace_id, user_id, agent_profile_id, provider, model_id, effort, agent_activity)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (workspace_id, user_id) DO UPDATE SET agent_profile_id = excluded.agent_profile_id, provider = excluded.provider,
			model_id = excluded.model_id, effort = excluded.effort, agent_activity = excluded.agent_activity,
			updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')`,
		workspace, user, p.AgentID, provider, model, p.Effort, p.AgentActivity)
	if err != nil {
		return err
	}
	return noteChange(ctx, tx, workspace, user, before, p)
}

func same[T comparable](a, b *T) bool { return a == b || a != nil && b != nil && *a == *b }

func noteChange(ctx context.Context, tx *sql.Tx, workspace, user int64, before, after Preferences) error {
	fields := audit.Changed(map[string]bool{
		"agent": !same(before.AgentID, after.AgentID), "model": !same(before.Model, after.Model), "effort": !same(before.Effort, after.Effort),
	})
	if len(fields) == 0 {
		return nil
	}
	return audit.Record(ctx, tx, audit.Event{Workspace: workspace, Actor: user, Action: audit.ChatDefaultsChanged,
		TargetType: audit.TargetUser, Target: user, Details: audit.Details{"fields": fields}})
}

func SetPermission(ctx context.Context, tx *sql.Tx, workspace, user int64, permission string) (changed bool, err error) {
	if permission != agentpolicy.PermissionsAsk && permission != agentpolicy.PermissionsAllowAll {
		return false, ErrInvalid
	}
	p, _, err := Load(ctx, tx, workspace, user)
	if err != nil || p.Permissions == permission {
		return false, err
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO chat_preferences (workspace_id, user_id, cli_permissions) VALUES (?, ?, ?)
		ON CONFLICT (workspace_id, user_id) DO UPDATE SET cli_permissions = excluded.cli_permissions,
			updated_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now')`, workspace, user, permission)
	return err == nil, err
}
