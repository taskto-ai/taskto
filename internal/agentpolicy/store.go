package agentpolicy

import (
	"cmp"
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
	db       *sql.DB
	reads    *sql.Tx
	now      func() time.Time
	recorder Recorder
	saved    func(ctx context.Context, tx *sql.Tx, workspace int64, denied []SpaceRef) error
}

func New(db *sql.DB) *Service { return &Service{db: db, now: time.Now} }

func (s *Service) WithClock(now func() time.Time) *Service {
	s.now = now
	return s
}

func (s *Service) OnSaved(saved func(ctx context.Context, tx *sql.Tx, workspace int64, denied []SpaceRef) error) {
	s.saved = saved
}

func (s *Service) On(tx *sql.Tx) *Service {
	on := *s
	on.reads = tx
	return &on
}

func On(a Admitter, tx *sql.Tx) Admitter {
	if s, ok := a.(*Service); ok && s != nil {
		return s.On(tx)
	}
	return a
}

func (s *Service) reader() querier {
	if s.reads != nil {
		return s.reads
	}
	return s.db
}

func (s *Service) Get(ctx context.Context, workspace int64) (Policy, error) {
	return load(ctx, s.reader(), workspace, true)
}

func (s *Service) Admit(ctx context.Context, req Request) (Decision, error) {
	if req.Kind == KindSpaceAccess && req.Space <= 0 {
		return Decision{}, ErrInvalidRequest
	}
	if req.Kind == KindModelUse && req.User > 0 {
		return s.admitModelFor(ctx, req)
	}
	p, err := load(ctx, s.reader(), req.Workspace, req.Kind == KindSpaceAccess)
	if err != nil {
		return Decision{}, err
	}
	return p.Admit(req)
}

func (s *Service) admitModelFor(ctx context.Context, req Request) (Decision, error) {
	if s.reads != nil {
		return admitModelIn(ctx, s.reads, req)
	}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return Decision{}, err
	}
	defer func() { _ = tx.Rollback() }()
	return admitModelIn(ctx, tx, req)
}

func admitModelIn(ctx context.Context, tx *sql.Tx, req Request) (Decision, error) {
	p, err := load(ctx, tx, req.Workspace, false)
	if err != nil {
		return Decision{}, err
	}
	narrowing, err := groupModels(ctx, tx, req.Workspace, req.User)
	if err != nil {
		return Decision{}, err
	}
	return p.admit(req, narrowing)
}

const (
	liveSpaces = `(SELECT json_group_array(json_object('id', s.id, 'generation', s.generation))
		FROM json_each(p.denied_spaces) j
		JOIN spaces s ON s.id = json_extract(j.value, '$.id') AND s.generation = json_extract(j.value, '$.generation')
			AND s.workspace_id = p.workspace_id AND s.kind = 'shared')`
	noSpaces = `'[]'`
)

func load(ctx context.Context, q querier, workspace int64, withSpaces bool) (Policy, error) {
	p := Default()
	spacesExpr := noSpaces
	if withSpaces {
		spacesExpr = liveSpaces
	}
	var classesJSON, approvalsJSON, modelsJSON, spacesJSON string
	var providers, logins int
	var updated string
	err := q.QueryRowContext(ctx, `SELECT p.version, p.denied_classes, p.approval_classes, p.allowed_models, p.deny_personal_providers, p.deny_personal_cli_logins, p.allow_all, p.updated_at, `+spacesExpr+`
		FROM agent_policies p WHERE p.workspace_id = ?`, workspace).
		Scan(&p.Version, &classesJSON, &approvalsJSON, &modelsJSON, &providers, &logins, &p.AllowAll, &updated, &spacesJSON)
	if errors.Is(err, sql.ErrNoRows) {
		return p, nil
	}
	if err != nil {
		return Policy{}, err
	}
	if err := json.Unmarshal([]byte(classesJSON), &p.DeniedClasses); err != nil {
		return Policy{}, err
	}
	if err := json.Unmarshal([]byte(approvalsJSON), &p.ApprovalClasses); err != nil {
		return Policy{}, err
	}
	if err := json.Unmarshal([]byte(modelsJSON), &p.AllowedModels); err != nil {
		return Policy{}, err
	}
	if err := json.Unmarshal([]byte(spacesJSON), &p.DeniedSpaces); err != nil {
		return Policy{}, err
	}
	slices.SortFunc(p.DeniedSpaces, func(a, b SpaceRef) int { return cmp.Compare(a.ID, b.ID) })
	p.DenyPersonalProviders, p.DenyPersonalCLILogins = providers == 1, logins == 1
	p.UpdatedAt = &updated
	return p, nil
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

func checkSpaces(ctx context.Context, q querier, workspace int64, refs []SpaceRef) error {
	for _, ref := range refs {
		var generation int64
		err := q.QueryRowContext(ctx, `SELECT generation FROM spaces WHERE id = ? AND workspace_id = ? AND kind = 'shared'`, ref.ID, workspace).Scan(&generation)
		if errors.Is(err, sql.ErrNoRows) {
			return &InvalidError{InvalidSpace}
		}
		if err != nil {
			return err
		}
		if generation != ref.Generation {
			return &InvalidError{InvalidSpaceChanged}
		}
	}
	return nil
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
	if err := checkSpaces(ctx, tx, workspace, want.rules.DeniedSpaces); err != nil {
		return Policy{}, false, err
	}
	if current.sameRules(want.rules) {
		return current, false, nil
	}
	spacesJSON, err := json.Marshal(want.rules.DeniedSpaces)
	if err != nil {
		return Policy{}, false, err
	}
	classesJSON, err := json.Marshal(want.rules.DeniedClasses)
	if err != nil {
		return Policy{}, false, err
	}
	approvalsJSON, err := json.Marshal(want.rules.ApprovalClasses)
	if err != nil {
		return Policy{}, false, err
	}
	modelsJSON, err := json.Marshal(want.rules.AllowedModels)
	if err != nil {
		return Policy{}, false, err
	}
	at := s.now().UTC().Format(timeFormat)
	_, err = tx.ExecContext(ctx, `INSERT INTO agent_policies (workspace_id, version, denied_classes, approval_classes, allowed_models, deny_personal_providers, deny_personal_cli_logins, allow_all, denied_spaces, updated_by, updated_at)
		VALUES (?, 1, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (workspace_id) DO UPDATE SET version = version + 1, denied_classes = excluded.denied_classes, approval_classes = excluded.approval_classes, allowed_models = excluded.allowed_models,
			deny_personal_providers = excluded.deny_personal_providers, deny_personal_cli_logins = excluded.deny_personal_cli_logins,
			allow_all = excluded.allow_all, denied_spaces = excluded.denied_spaces, updated_by = excluded.updated_by, updated_at = excluded.updated_at`,
		workspace, string(classesJSON), string(approvalsJSON), string(modelsJSON), boolInt(want.rules.DenyPersonalProviders), boolInt(want.rules.DenyPersonalCLILogins),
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
	if s.saved != nil {
		if err := s.saved(ctx, tx, workspace, newlyDenied(current, saved)); err != nil {
			return Policy{}, false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return Policy{}, false, err
	}
	return saved, true, nil
}

func newlyDenied(before, after Policy) []SpaceRef {
	return slices.DeleteFunc(slices.Clone(after.DeniedSpaces), func(r SpaceRef) bool { return slices.Contains(before.DeniedSpaces, r) })
}

func changeDetails(before, after Policy) audit.Details {
	fields := []string{}
	details := audit.Details{"version": after.Version}
	if !slices.Equal(before.DeniedClasses, after.DeniedClasses) {
		fields = append(fields, "denied_classes")
		details["denied_classes"] = append([]string{}, after.DeniedClasses...)
	}
	if !slices.Equal(before.ApprovalClasses, after.ApprovalClasses) {
		fields = append(fields, "approval_classes")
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
