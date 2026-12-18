package agentpolicy

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
)

const timeFormat = "2006-01-02T15:04:05.000Z"

var ErrNotAdmin = apierr.New(http.StatusForbidden, apierr.CodeAdminOnly, "only a workspace admin can do this")

type ChangedError struct{ Current Policy }

func (e *ChangedError) Error() string { return "the agent policy changed since it was read" }

type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

type Service struct {
	db  *sql.DB
	now func() time.Time
}

func New(db *sql.DB) *Service { return &Service{db: db, now: time.Now} }

func (s *Service) WithClock(now func() time.Time) *Service {
	s.now = now
	return s
}

type spaceRef struct {
	ID         int64 `json:"id"`
	Generation int64 `json:"generation"`
}

func (s *Service) Get(ctx context.Context, workspace int64) (Policy, error) {
	return load(ctx, s.db, workspace, true)
}

func (s *Service) Admit(ctx context.Context, req Request) (Decision, error) {
	if req.Kind == KindSpaceAccess && req.Space <= 0 {
		return Decision{}, ErrInvalidRequest
	}
	p, err := load(ctx, s.db, req.Workspace, req.Kind == KindSpaceAccess)
	if err != nil {
		return Decision{}, err
	}
	return p.Admit(req)
}

func load(ctx context.Context, q querier, workspace int64, withSpaces bool) (Policy, error) {
	p := Default()
	var classesJSON, modelsJSON string
	var providers, logins int
	var updated string
	err := q.QueryRowContext(ctx, `SELECT version, denied_classes, allowed_models, deny_personal_providers, deny_personal_cli_logins, allow_all, updated_at
		FROM agent_policies WHERE workspace_id = ?`, workspace).
		Scan(&p.Version, &classesJSON, &modelsJSON, &providers, &logins, &p.AllowAll, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return p, nil
	}
	if err != nil {
		return Policy{}, err
	}
	if err := json.Unmarshal([]byte(classesJSON), &p.DeniedClasses); err != nil {
		return Policy{}, err
	}
	if err := json.Unmarshal([]byte(modelsJSON), &p.AllowedModels); err != nil {
		return Policy{}, err
	}
	p.DenyPersonalProviders, p.DenyPersonalCLILogins = providers == 1, logins == 1
	p.UpdatedAt = &updated
	if withSpaces {
		if p.DeniedSpaces, err = liveDeniedSpaces(ctx, q, workspace); err != nil {
			return Policy{}, err
		}
	}
	return p, nil
}

func liveDeniedSpaces(ctx context.Context, q querier, workspace int64) ([]int64, error) {
	rows, err := q.QueryContext(ctx, `SELECT s.id FROM agent_policies p, json_each(p.denied_spaces) j
		JOIN spaces s ON s.id = json_extract(j.value, '$.id') AND s.generation = json_extract(j.value, '$.generation')
			AND s.workspace_id = p.workspace_id AND s.kind = 'shared'
		WHERE p.workspace_id = ? ORDER BY s.id`, workspace)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

func mustAdmin(ctx context.Context, q querier, workspace, user int64) error {
	role, member, err := auth.MemberRole(ctx, q, workspace, user)
	if err != nil {
		return err
	}
	if !member || role != auth.RoleAdmin {
		return ErrNotAdmin
	}
	return nil
}

func spaceRefs(ctx context.Context, q querier, workspace int64, ids []int64) ([]spaceRef, error) {
	refs := make([]spaceRef, 0, len(ids))
	for _, id := range ids {
		ref := spaceRef{ID: id}
		err := q.QueryRowContext(ctx, `SELECT generation FROM spaces WHERE id = ? AND workspace_id = ? AND kind = 'shared'`, id, workspace).Scan(&ref.Generation)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, &InvalidError{InvalidSpace}
		}
		if err != nil {
			return nil, err
		}
		refs = append(refs, ref)
	}
	return refs, nil
}

func (s *Service) Save(ctx context.Context, workspace, admin int64, in Update) (Policy, bool, error) {
	want, err := in.check()
	if err != nil {
		return Policy{}, false, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Policy{}, false, err
	}
	defer func() { _ = tx.Rollback() }()
	if err := mustAdmin(ctx, tx, workspace, admin); err != nil {
		return Policy{}, false, err
	}
	current, err := load(ctx, tx, workspace, true)
	if err != nil {
		return Policy{}, false, err
	}
	if want.version != current.Version {
		return Policy{}, false, &ChangedError{Current: current}
	}
	refs, err := spaceRefs(ctx, tx, workspace, want.rules.DeniedSpaces)
	if err != nil {
		return Policy{}, false, err
	}
	if current.sameRules(want.rules) {
		return current, false, nil
	}
	spacesJSON, err := json.Marshal(refs)
	if err != nil {
		return Policy{}, false, err
	}
	classesJSON, err := json.Marshal(want.rules.DeniedClasses)
	if err != nil {
		return Policy{}, false, err
	}
	modelsJSON, err := json.Marshal(want.rules.AllowedModels)
	if err != nil {
		return Policy{}, false, err
	}
	at := s.now().UTC().Format(timeFormat)
	_, err = tx.ExecContext(ctx, `INSERT INTO agent_policies (workspace_id, version, denied_classes, allowed_models, deny_personal_providers, deny_personal_cli_logins, allow_all, denied_spaces, updated_by, updated_at)
		VALUES (?, 1, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (workspace_id) DO UPDATE SET version = version + 1, denied_classes = excluded.denied_classes, allowed_models = excluded.allowed_models,
			deny_personal_providers = excluded.deny_personal_providers, deny_personal_cli_logins = excluded.deny_personal_cli_logins,
			allow_all = excluded.allow_all, denied_spaces = excluded.denied_spaces, updated_by = excluded.updated_by, updated_at = excluded.updated_at`,
		workspace, string(classesJSON), string(modelsJSON), boolInt(want.rules.DenyPersonalProviders), boolInt(want.rules.DenyPersonalCLILogins),
		want.rules.AllowAll, string(spacesJSON), admin, at)
	if err != nil {
		return Policy{}, false, err
	}
	saved := want.rules
	saved.Version = current.Version + 1
	saved.UpdatedAt = &at
	if err := audit.Record(ctx, tx, audit.Event{Workspace: workspace, Actor: admin, Action: audit.AgentPolicyChanged,
		TargetType: audit.TargetWorkspace, Target: workspace, Details: changeDetails(current, saved)}); err != nil {
		return Policy{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return Policy{}, false, err
	}
	return saved, true, nil
}

func changeDetails(before, after Policy) audit.Details {
	fields := []string{}
	details := audit.Details{"version": after.Version}
	if !slices.Equal(before.DeniedClasses, after.DeniedClasses) {
		fields = append(fields, "denied_classes")
		details["denied_classes"] = append([]string{}, after.DeniedClasses...)
	}
	if !slices.Equal(before.AllowedModels, after.AllowedModels) {
		fields = append(fields, "allowed_models")
		details["allowed_models"] = int64(len(after.AllowedModels))
	}
	if before.DenyPersonalProviders != after.DenyPersonalProviders {
		fields = append(fields, "deny_personal_providers")
		details["deny_personal_providers"] = after.DenyPersonalProviders
	}
	if before.DenyPersonalCLILogins != after.DenyPersonalCLILogins {
		fields = append(fields, "deny_personal_cli_logins")
		details["deny_personal_cli_logins"] = after.DenyPersonalCLILogins
	}
	if before.AllowAll != after.AllowAll {
		fields = append(fields, "allow_all")
		details["allow_all"] = after.AllowAll
	}
	if !slices.Equal(before.DeniedSpaces, after.DeniedSpaces) {
		fields = append(fields, "denied_spaces")
		details["denied_spaces"] = int64(len(after.DeniedSpaces))
	}
	details["fields"] = fields
	return details
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
