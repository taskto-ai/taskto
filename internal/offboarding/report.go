package offboarding

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
)

var (
	ErrNotAdmin      = apierr.New(http.StatusForbidden, apierr.CodeAdminOnly, "only a workspace admin can do this")
	ErrMemberMissing = apierr.New(http.StatusNotFound, apierr.CodeMemberNotFound, "member not found")
)

const timeFormat = "2006-01-02T15:04:05.000Z"

var reminderKinds = []any{"card.due-reminder", "card.overdue", "app.record-reminder"}

type Report struct {
	Member           Member        `json:"member"`
	Routines         []Routine     `json:"routines" apitypes:"nonnull"`
	AppSchedules     []AppSchedule `json:"app_schedules" apitypes:"nonnull"`
	AccessTokens     AccessTokens  `json:"access_tokens"`
	CLIAccounts      []CLIAccounts `json:"cli_accounts" apitypes:"nonnull"`
	ProviderAccounts int           `json:"provider_accounts"`
	Connections      []Connection  `json:"connections" apitypes:"nonnull"`
	Conversations    Conversations `json:"conversations"`
	Computers        Computers     `json:"computers"`
	Skills           int           `json:"skills"`
	AgentProfiles    int           `json:"agent_profiles"`
	Reminders        int           `json:"reminders"`
	MemoryNotes      int           `json:"memory_notes"`
}

type Member struct {
	ID       int64     `json:"id"`
	Name     string    `json:"name"`
	Role     auth.Role `json:"role"`
	Disabled bool      `json:"disabled"`
}

type Routine struct {
	ID     int64  `json:"id"`
	Title  string `json:"title"`
	Paused bool   `json:"paused"`
}

type AppSchedule struct {
	SpaceID   int64   `json:"space_id"`
	SpaceName *string `json:"space_name"`
	AppID     *int64  `json:"app_id"`
	AppName   *string `json:"app_name"`
	Schedule  *string `json:"schedule"`
	Paused    bool    `json:"paused"`
}

type AccessTokens struct {
	Count      int `json:"count"`
	Assistants int `json:"assistants"`
}

type CLIAccounts struct {
	CLI   string `json:"cli"`
	Count int    `json:"count"`
}

type Computers struct {
	Granted int `json:"granted"`
	Paired  int `json:"paired"`
}

type Connection struct {
	IntegrationID int64  `json:"integration_id"`
	Name          string `json:"name"`
	Provider      string `json:"provider"`
}

type Conversations struct {
	SharedByThem   int `json:"shared_by_them"`
	Readers        int `json:"readers"`
	SharedWithThem int `json:"shared_with_them"`
}

type Service struct {
	db     *sql.DB
	access *access.Checker
	now    func() time.Time
}

func New(db *sql.DB, spaces *access.Checker) *Service {
	return &Service{db: db, access: spaces, now: time.Now}
}

func (s *Service) WithClock(now func() time.Time) *Service {
	s.now = now
	return s
}

type queryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

func (s *Service) View(ctx context.Context, workspace, admin, user int64) (Report, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return Report{}, err
	}
	defer func() { _ = tx.Rollback() }()
	r, err := s.read(ctx, tx, workspace, admin, user)
	if err != nil {
		return Report{}, err
	}
	if err := audit.Record(ctx, tx, audit.Event{
		Workspace: workspace, Actor: admin, Action: audit.OffboardingReportViewed,
		TargetType: audit.TargetUser, Target: user,
	}); err != nil {
		return Report{}, err
	}
	if err := tx.Commit(); err != nil {
		return Report{}, err
	}
	return r, nil
}

func (s *Service) read(ctx context.Context, tx *sql.Tx, workspace, admin, user int64) (Report, error) {
	role, member, err := auth.MemberRole(ctx, tx, workspace, admin)
	if err != nil {
		return Report{}, err
	}
	if !member || role != auth.RoleAdmin {
		return Report{}, ErrNotAdmin
	}
	r := Report{}
	err = tx.QueryRowContext(ctx, `SELECT u.id, u.name, m.role, u.disabled_at IS NOT NULL
		FROM memberships m JOIN users u ON u.id = m.user_id WHERE m.workspace_id = ? AND m.user_id = ?`, workspace, user).
		Scan(&r.Member.ID, &r.Member.Name, &r.Member.Role, &r.Member.Disabled)
	if errors.Is(err, sql.ErrNoRows) {
		return Report{}, ErrMemberMissing
	}
	if err != nil {
		return Report{}, err
	}
	steps := []func(context.Context, *sql.Tx, *Report, int64, int64) error{
		routines, s.appSchedules(admin), s.tokens, cliAccounts, counts, connections, conversations,
	}
	for _, step := range steps {
		if err := step(ctx, tx, &r, workspace, user); err != nil {
			return Report{}, err
		}
	}
	return r, nil
}

func routines(ctx context.Context, tx *sql.Tx, r *Report, workspace, user int64) error {
	r.Routines = []Routine{}
	return each(ctx, tx, `SELECT id, title, paused_at IS NOT NULL FROM routines WHERE workspace_id = ? AND owner_id = ? ORDER BY id`,
		[]any{workspace, user}, func(rows *sql.Rows) error {
			var v Routine
			if err := rows.Scan(&v.ID, &v.Title, &v.Paused); err != nil {
				return err
			}
			r.Routines = append(r.Routines, v)
			return nil
		})
}

type scheduleRow struct {
	space     int64
	shared    bool
	spaceName string
	app       int64
	appName   string
	name      string
	paused    bool
}

func (s *Service) appSchedules(admin int64) func(context.Context, *sql.Tx, *Report, int64, int64) error {
	return func(ctx context.Context, tx *sql.Tx, r *Report, workspace, user int64) error {
		var found []scheduleRow
		err := each(ctx, tx, `SELECT sp.id, sp.kind = 'shared', sp.name, a.id, a.name, sch.name, sch.paused_at IS NOT NULL
			FROM app_schedules sch JOIN apps a ON a.id = sch.app_id JOIN spaces sp ON sp.id = a.space_id
			WHERE sp.workspace_id = ? AND sch.runner_id = ? AND a.archived_at IS NULL
			ORDER BY sp.id, a.id, sch.name`, []any{workspace, user}, func(rows *sql.Rows) error {
			var v scheduleRow
			if err := rows.Scan(&v.space, &v.shared, &v.spaceName, &v.app, &v.appName, &v.name, &v.paused); err != nil {
				return err
			}
			found = append(found, v)
			return nil
		})
		if err != nil {
			return err
		}
		views := map[int64]map[int64]access.AppAccess{}
		r.AppSchedules = []AppSchedule{}
		for _, v := range found {
			item := AppSchedule{SpaceID: v.space, Paused: v.paused}
			if v.shared {
				item.SpaceName = &v.spaceName
			}
			apps, seen := views[v.space]
			if !seen {
				if apps, err = s.appsAdminViews(ctx, tx, admin, v.space); err != nil {
					return err
				}
				views[v.space] = apps
			}
			if apps[v.app].View {
				item.AppID, item.AppName, item.Schedule = &v.app, &v.appName, &v.name
			}
			r.AppSchedules = append(r.AppSchedules, item)
		}
		return nil
	}
}

func (s *Service) appsAdminViews(ctx context.Context, tx *sql.Tx, admin, space int64) (map[int64]access.AppAccess, error) {
	on := s.access.On(tx)
	sp, err := on.CheckTx(ctx, tx, admin, space)
	if errors.Is(err, access.ErrNotFound) {
		return nil, nil
	}
	if err != nil || !sp.Access.Allows(access.Read) {
		return nil, err
	}
	return on.AppsIn(ctx, admin, sp)
}

func (s *Service) tokens(ctx context.Context, tx *sql.Tx, r *Report, workspace, user int64) error {
	return tx.QueryRowContext(ctx, `SELECT count(*), count(assistant) FROM access_tokens
		WHERE workspace_id = ? AND user_id = ? AND (expires_at IS NULL OR expires_at > ?)`,
		workspace, user, s.now().UTC().Format(timeFormat)).Scan(&r.AccessTokens.Count, &r.AccessTokens.Assistants)
}

func cliAccounts(ctx context.Context, tx *sql.Tx, r *Report, _, user int64) error {
	r.CLIAccounts = []CLIAccounts{}
	return each(ctx, tx, `SELECT cli, count(*) FROM cli_accounts
		WHERE user_id = ? AND shared_account_id IS NULL GROUP BY cli ORDER BY cli`, []any{user}, func(rows *sql.Rows) error {
		var v CLIAccounts
		if err := rows.Scan(&v.CLI, &v.Count); err != nil {
			return err
		}
		r.CLIAccounts = append(r.CLIAccounts, v)
		return nil
	})
}

func counts(ctx context.Context, tx *sql.Tx, r *Report, workspace, user int64) error {
	return tx.QueryRowContext(ctx, `SELECT
		(SELECT count(*) FROM provider_accounts WHERE user_id = ?1),
		(SELECT count(*) FROM node_workspaces g JOIN nodes n ON n.id = g.node_id
			WHERE g.workspace_id = ?2 AND g.user_id = ?1 AND n.removed_at IS NULL),
		(SELECT count(*) FROM nodes WHERE user_id = ?1 AND confirmed_at IS NOT NULL AND removed_at IS NULL),
		(SELECT count(*) FROM skills WHERE scope = 'user' AND workspace_id = ?2 AND user_id = ?1),
		(SELECT count(*) FROM agent_profiles WHERE scope = 'user' AND workspace_id = ?2 AND user_id = ?1),
		(SELECT count(*) FROM scheduled_jobs WHERE workspace_id = ?2 AND user_id = ?1
			AND state IN ('pending', 'running') AND kind IN (?3, ?4, ?5)),
		(SELECT count(*) FROM memory_notes WHERE workspace_id = ?2 AND user_id = ?1)`,
		append([]any{user, workspace}, reminderKinds...)...).
		Scan(&r.ProviderAccounts, &r.Computers.Granted, &r.Computers.Paired, &r.Skills, &r.AgentProfiles, &r.Reminders, &r.MemoryNotes)
}

func connections(ctx context.Context, tx *sql.Tx, r *Report, workspace, user int64) error {
	r.Connections = []Connection{}
	return each(ctx, tx, `SELECT i.id, i.display_name, i.provider FROM integration_connections c
		JOIN integrations i ON i.id = c.integration_id
		WHERE i.workspace_id = ? AND c.user_id = ? ORDER BY i.id`, []any{workspace, user}, func(rows *sql.Rows) error {
		var v Connection
		if err := rows.Scan(&v.IntegrationID, &v.Name, &v.Provider); err != nil {
			return err
		}
		r.Connections = append(r.Connections, v)
		return nil
	})
}

func conversations(ctx context.Context, tx *sql.Tx, r *Report, workspace, user int64) error {
	return tx.QueryRowContext(ctx, `SELECT
		(SELECT count(DISTINCT c.id) FROM conversations c JOIN conversation_members cm ON cm.conversation_id = c.id
			WHERE c.workspace_id = ?1 AND c.owner_id = ?2),
		(SELECT count(DISTINCT cm.user_id) FROM conversations c JOIN conversation_members cm ON cm.conversation_id = c.id
			WHERE c.workspace_id = ?1 AND c.owner_id = ?2),
		(SELECT count(*) FROM conversation_members cm JOIN conversations c ON c.id = cm.conversation_id
			WHERE c.workspace_id = ?1 AND cm.user_id = ?2)`, workspace, user).
		Scan(&r.Conversations.SharedByThem, &r.Conversations.Readers, &r.Conversations.SharedWithThem)
}

func each(ctx context.Context, q queryer, query string, args []any, scan func(*sql.Rows) error) error {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}
