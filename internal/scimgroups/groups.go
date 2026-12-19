package scimgroups

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
)

const (
	MaxMembers = 5000
	MaxGroups  = 2000
	maxName    = 255
)

var (
	ErrNotFound      = errors.New("no such group in this workspace")
	ErrExists        = errors.New("a group of this workspace has that name")
	ErrInvalid       = errors.New("the group's attributes aren't valid")
	ErrUnknownMember = errors.New("a member isn't a person this workspace's directory manages")
	ErrSpaceNotFound = errors.New("no such shared space in this workspace")
	ErrNotAdmin      = errors.New("only a workspace admin can map groups")
	ErrLastAdmin     = auth.ErrLastAdmin
)

type Service struct {
	db       *sql.DB
	accounts *auth.Service
	spaces   *access.Checker
}

func New(db *sql.DB, accounts *auth.Service, spaces *access.Checker) *Service {
	return &Service{db: db, accounts: accounts, spaces: spaces}
}

type Member struct {
	ID   int64
	Name string
}

type Group struct {
	ID         int64
	ExternalID string
	Name       string
	CreatedAt  string
	Members    []Member
}

type Input struct {
	ExternalID *string
	Name       string
	Members    []int64
}

type MemberOp struct {
	Kind string
	IDs  []int64
}

const (
	OpAdd     = "add"
	OpRemove  = "remove"
	OpReplace = "replace"
)

type Change struct {
	Name       *string
	ExternalID *string
	Members    []MemberOp
}

type Page struct {
	Groups []Group
	Total  int
}

func (s *Service) write(ctx context.Context, fn func(*sql.Tx) error) (err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			if rbErr := tx.Rollback(); !errors.Is(rbErr, sql.ErrTxDone) {
				err = errors.Join(err, rbErr)
			}
		}
	}()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

func cleanName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > maxName || strings.ContainsFunc(name, func(r rune) bool { return r < ' ' || r == 0x7f }) {
		return "", ErrInvalid
	}
	return name, nil
}

func cleanExternalID(id *string) (any, error) {
	if id == nil || *id == "" {
		return nil, nil
	}
	if len(*id) > maxName {
		return nil, ErrInvalid
	}
	return *id, nil
}

func scanGroup(row interface{ Scan(...any) error }) (Group, error) {
	var g Group
	var external sql.NullString
	err := row.Scan(&g.ID, &external, &g.Name, &g.CreatedAt)
	g.ExternalID = external.String
	return g, err
}

const groupColumns = `id, external_id, display_name, created_at`

func (s *Service) members(ctx context.Context, q querier, ids ...int64) (map[int64][]Member, error) {
	out := map[int64][]Member{}
	if len(ids) == 0 {
		return out, nil
	}
	args := make([]any, len(ids))
	marks := make([]string, len(ids))
	for i, id := range ids {
		args[i], marks[i] = id, "?"
	}
	rows, err := q.QueryContext(ctx, `SELECT gm.group_id, u.id, u.name FROM scim_group_members gm
		JOIN users u ON u.id = gm.user_id WHERE gm.group_id IN (`+strings.Join(marks, ",")+`) ORDER BY u.id`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var group int64
		var m Member
		if err := rows.Scan(&group, &m.ID, &m.Name); err != nil {
			return nil, err
		}
		out[group] = append(out[group], m)
	}
	return out, rows.Err()
}

func (s *Service) load(ctx context.Context, q querier, workspaceID, id int64) (Group, error) {
	g, err := scanGroup(q.QueryRowContext(ctx, `SELECT `+groupColumns+` FROM scim_groups WHERE id = ? AND workspace_id = ?`, id, workspaceID))
	if errors.Is(err, sql.ErrNoRows) {
		return Group{}, ErrNotFound
	}
	if err != nil {
		return Group{}, err
	}
	members, err := s.members(ctx, q, id)
	g.Members = members[id]
	return g, err
}

func (s *Service) Get(ctx context.Context, workspaceID, id int64) (Group, error) {
	return s.load(ctx, s.db, workspaceID, id)
}

type Filter struct {
	DisplayName string
	ExternalID  string
}

const matching = ` WHERE workspace_id = ? AND (? = '' OR display_name = ?) AND (? = '' OR external_id = ?)`

func (s *Service) List(ctx context.Context, workspaceID int64, f Filter, offset, limit int) (Page, error) {
	args := []any{workspaceID, f.DisplayName, f.DisplayName, f.ExternalID, f.ExternalID}
	var page Page
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM scim_groups`+matching, args...).Scan(&page.Total); err != nil {
		return page, err
	}
	if limit <= 0 {
		return page, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT `+groupColumns+` FROM scim_groups`+matching+` ORDER BY id LIMIT ? OFFSET ?`, append(args, limit, offset)...)
	if err != nil {
		return page, err
	}
	var ids []int64
	for rows.Next() {
		g, err := scanGroup(rows)
		if err != nil {
			rows.Close()
			return page, err
		}
		page.Groups = append(page.Groups, g)
		ids = append(ids, g.ID)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return page, err
	}
	members, err := s.members(ctx, s.db, ids...)
	if err != nil {
		return page, err
	}
	for i := range page.Groups {
		page.Groups[i].Members = members[page.Groups[i].ID]
	}
	return page, nil
}

func listedUser(ctx context.Context, tx *sql.Tx, workspaceID, userID int64) (bool, error) {
	var ok bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM scim_users su
		LEFT JOIN memberships m ON m.workspace_id = su.workspace_id AND m.user_id = su.user_id
		WHERE su.workspace_id = ? AND su.user_id = ? AND su.source = 'scim' AND su.deleted_at IS NULL AND (m.user_id IS NULL OR m.source = 'scim'))`,
		workspaceID, userID).Scan(&ok)
	return ok, err
}

func departed(ctx context.Context, tx *sql.Tx, workspaceID, userID int64) (bool, error) {
	var gone bool
	err := tx.QueryRowContext(ctx, `SELECT
		EXISTS (SELECT 1 FROM scim_users WHERE workspace_id = ? AND user_id = ? AND source = 'scim' AND deleted_at IS NOT NULL)
		OR (NOT EXISTS (SELECT 1 FROM users WHERE id = ?) AND ? <= (SELECT high FROM user_ids WHERE id = 1))`,
		workspaceID, userID, userID, userID).Scan(&gone)
	return gone, err
}

func (s *Service) Create(ctx context.Context, workspaceID int64, in Input) (Group, error) {
	ctx = audit.AsProvisioningClient(ctx)
	name, err := cleanName(in.Name)
	if err != nil {
		return Group{}, err
	}
	external, err := cleanExternalID(in.ExternalID)
	if err != nil {
		return Group{}, err
	}
	members := dedupe(in.Members)
	if len(members) > MaxMembers {
		return Group{}, ErrInvalid
	}
	var run applied
	var id int64
	err = s.write(ctx, func(tx *sql.Tx) error {
		var count int
		if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM scim_groups WHERE workspace_id = ?`, workspaceID).Scan(&count); err != nil {
			return err
		}
		if count >= MaxGroups {
			return ErrInvalid
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO scim_groups (workspace_id, external_id, display_name) VALUES (?, ?, ?)
			ON CONFLICT (workspace_id, display_name) DO NOTHING`, workspaceID, external, name)
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil {
			return err
		} else if n == 0 {
			return ErrExists
		}
		if id, err = res.LastInsertId(); err != nil {
			return err
		}
		if err := s.addMembers(ctx, tx, workspaceID, id, members); err != nil {
			return err
		}
		if err := audit.Record(ctx, tx, audit.Event{Workspace: workspaceID, Action: audit.SCIMGroupCreated,
			TargetType: audit.TargetSCIMGroup, Target: id, Details: audit.Details{"members": len(members)}}); err != nil {
			return err
		}
		return s.reconcile(ctx, tx, workspaceID, id, members, &run)
	})
	if err != nil {
		s.refused(ctx, workspaceID, err)
		return Group{}, err
	}
	run.notify(s.spaces)
	return s.Get(ctx, workspaceID, id)
}

func dedupe(ids []int64) []int64 {
	out := slices.Clone(ids)
	slices.Sort(out)
	return slices.Compact(out)
}

func (s *Service) addMembers(ctx context.Context, tx *sql.Tx, workspaceID, group int64, ids []int64) error {
	for _, id := range ids {
		ok, err := listedUser(ctx, tx, workspaceID, id)
		if err != nil {
			return err
		}
		if !ok {
			return ErrUnknownMember
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO scim_group_members (group_id, user_id) VALUES (?, ?) ON CONFLICT DO NOTHING`, group, id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) Change(ctx context.Context, workspaceID, id int64, ch Change) (Group, error) {
	ctx = audit.AsProvisioningClient(ctx)
	var run applied
	err := s.write(ctx, func(tx *sql.Tx) error {
		g, err := s.load(ctx, tx, workspaceID, id)
		if err != nil {
			return err
		}
		fields, err := s.rename(ctx, tx, g, ch)
		if err != nil {
			return err
		}
		have := make([]int64, len(g.Members))
		for i, m := range g.Members {
			have[i] = m.ID
		}
		want := slices.Clone(have)
		for _, op := range ch.Members {
			switch op.Kind {
			case OpAdd:
				want = dedupe(append(want, op.IDs...))
			case OpRemove:
				want = slices.DeleteFunc(want, func(u int64) bool { return slices.Contains(op.IDs, u) })
			case OpReplace:
				want = dedupe(op.IDs)
			}
		}
		if len(want) > MaxMembers {
			return ErrInvalid
		}
		added := slices.DeleteFunc(slices.Clone(want), func(u int64) bool { return slices.Contains(have, u) })
		for _, u := range slices.Clone(added) {
			if listed, err := listedUser(ctx, tx, workspaceID, u); err != nil {
				return err
			} else if listed {
				continue
			}
			if gone, err := departed(ctx, tx, workspaceID, u); err != nil {
				return err
			} else if gone {
				added = slices.DeleteFunc(added, func(x int64) bool { return x == u })
				want = slices.DeleteFunc(want, func(x int64) bool { return x == u })
			}
		}
		removed := slices.DeleteFunc(slices.Clone(have), func(u int64) bool { return slices.Contains(want, u) })
		if err := s.addMembers(ctx, tx, workspaceID, id, added); err != nil {
			return err
		}
		for _, u := range removed {
			if _, err := tx.ExecContext(ctx, `DELETE FROM scim_group_members WHERE group_id = ? AND user_id = ?`, id, u); err != nil {
				return err
			}
		}
		if len(added)+len(removed) > 0 {
			fields = append(fields, "members")
		}
		if len(fields) == 0 {
			return nil
		}
		slices.Sort(fields)
		if err := audit.Record(ctx, tx, audit.Event{Workspace: workspaceID, Action: audit.SCIMGroupChanged,
			TargetType: audit.TargetSCIMGroup, Target: id, Details: audit.Details{
				"fields": fields, "members_added": len(added), "members_removed": len(removed)}}); err != nil {
			return err
		}
		return s.reconcile(ctx, tx, workspaceID, id, append(added, removed...), &run)
	})
	if err != nil {
		s.refused(ctx, workspaceID, err)
		return Group{}, err
	}
	run.notify(s.spaces)
	return s.Get(ctx, workspaceID, id)
}

func (s *Service) rename(ctx context.Context, tx *sql.Tx, g Group, ch Change) ([]string, error) {
	var fields []string
	if ch.Name != nil {
		name, err := cleanName(*ch.Name)
		if err != nil {
			return nil, err
		}
		if name != g.Name {
			res, err := tx.ExecContext(ctx, `UPDATE scim_groups SET display_name = ? WHERE id = ?
				AND NOT EXISTS (SELECT 1 FROM scim_groups WHERE workspace_id = (SELECT workspace_id FROM scim_groups WHERE id = ?) AND display_name = ?)`,
				name, g.ID, g.ID, name)
			if err != nil {
				return nil, err
			}
			if n, err := res.RowsAffected(); err != nil {
				return nil, err
			} else if n == 0 {
				return nil, ErrExists
			}
			fields = append(fields, "name")
		}
	}
	if ch.ExternalID != nil {
		external, err := cleanExternalID(ch.ExternalID)
		if err != nil {
			return nil, err
		}
		if next, _ := external.(string); next != g.ExternalID {
			if _, err := tx.ExecContext(ctx, `UPDATE scim_groups SET external_id = ? WHERE id = ?`, external, g.ID); err != nil {
				return nil, err
			}
			fields = append(fields, "externalId")
		}
	}
	return fields, nil
}

func (s *Service) Delete(ctx context.Context, workspaceID, id int64) error {
	ctx = audit.AsProvisioningClient(ctx)
	var run applied
	err := s.write(ctx, func(tx *sql.Tx) error {
		g, err := s.load(ctx, tx, workspaceID, id)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM scim_groups WHERE id = ?`, id); err != nil {
			return err
		}
		users := make([]int64, len(g.Members))
		for i, m := range g.Members {
			users[i] = m.ID
		}
		if err := audit.Record(ctx, tx, audit.Event{Workspace: workspaceID, Action: audit.SCIMGroupRemoved,
			TargetType: audit.TargetSCIMGroup, Target: id, TargetCreated: g.CreatedAt, Details: audit.Details{"members": len(users)}}); err != nil {
			return err
		}
		return s.reconcile(ctx, tx, workspaceID, id, users, &run)
	})
	if err != nil {
		s.refused(ctx, workspaceID, err)
		return err
	}
	run.notify(s.spaces)
	return nil
}

func (s *Service) refused(ctx context.Context, workspaceID int64, err error) {
	s.accounts.RefuseDirectoryLastAdmin(ctx, workspaceID, err)
}
