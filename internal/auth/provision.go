package auth

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"taskto.ai/taskto/internal/audit"
)

var (
	ErrProvisionedNotFound = errors.New("no such person is managed by the directory")
	ErrProvisionedExists   = errors.New("the email or identity belongs to an account the directory doesn't manage")
	ErrProvisionInvalid    = errors.New("the attributes aren't valid")
	ErrNotAdmin            = errors.New("only a workspace admin can hand a member to the directory")
	ErrAdoptElsewhere      = errors.New("the member belongs to a workspace the admin doesn't administer")
	ErrLastAdmin           = errLastAdmin
	ErrDeletionPending     = errDeletionPending
)

type ProvisionedUser struct {
	ID         int64
	Email      string
	Name       string
	Issuer     string
	ExternalID string
	CreatedAt  string
	Active     bool
}

const (
	ProvisionedBySCIM      = "scim"
	ProvisionedByDirectory = "directory"
)

type ProvisionInput struct {
	Issuer     string
	ExternalID string
	Email      string
	Name       string
	Active     bool
}

type ProvisionChange struct {
	Email  *string
	Name   *string
	Active *bool
}

type ProvisionedPage struct {
	Users []ProvisionedUser
	Total int
}

const provisionedColumns = `u.id, u.email, u.name, su.issuer, su.external_id, su.created_at,
	(m.user_id IS NOT NULL AND u.disabled_at IS NULL)`

const provisionedFrom = `FROM scim_users su
	JOIN users u ON u.id = su.user_id
	LEFT JOIN memberships m ON m.workspace_id = su.workspace_id AND m.user_id = su.user_id
	WHERE su.workspace_id = ? AND su.source = ? AND su.deleted_at IS NULL AND (m.user_id IS NULL OR m.source = 'scim')`

type rowScanner interface{ Scan(dest ...any) error }

func scanProvisioned(row rowScanner) (ProvisionedUser, error) {
	var p ProvisionedUser
	err := row.Scan(&p.ID, &p.Email, &p.Name, &p.Issuer, &p.ExternalID, &p.CreatedAt, &p.Active)
	return p, err
}

type ProvisionedFeed struct {
	svc    *Service
	source string
}

func (s *Service) ProvisionedFeed(source string) ProvisionedFeed {
	return ProvisionedFeed{svc: s, source: source}
}

func (s *Service) ProvisionedUser(ctx context.Context, workspaceID, userID int64) (ProvisionedUser, error) {
	return s.ProvisionedFeed(ProvisionedBySCIM).ProvisionedUser(ctx, workspaceID, userID)
}

func (f ProvisionedFeed) ProvisionedUser(ctx context.Context, workspaceID, userID int64) (ProvisionedUser, error) {
	return provisionedUser(ctx, f.svc.db, workspaceID, f.source, userID)
}

func provisionedUser(ctx context.Context, q querier, workspaceID int64, source string, userID int64) (ProvisionedUser, error) {
	p, err := scanProvisioned(q.QueryRowContext(ctx,
		`SELECT `+provisionedColumns+` `+provisionedFrom+` AND su.user_id = ?`, workspaceID, source, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return ProvisionedUser{}, ErrProvisionedNotFound
	}
	return p, err
}

const (
	countProvisioned        = `SELECT count(*) ` + provisionedFrom
	countProvisionedByEmail = countProvisioned + ` AND u.email = ?`
	listProvisioned         = `SELECT ` + provisionedColumns + ` ` + provisionedFrom + ` ORDER BY u.id LIMIT ? OFFSET ?`
	listProvisionedByEmail  = `SELECT ` + provisionedColumns + ` ` + provisionedFrom + ` AND u.email = ? ORDER BY u.id LIMIT ? OFFSET ?`
)

func (s *Service) ProvisionedUsers(ctx context.Context, workspaceID int64, email string, offset, limit int) (ProvisionedPage, error) {
	return s.ProvisionedFeed(ProvisionedBySCIM).ProvisionedUsers(ctx, workspaceID, email, offset, limit)
}

func (f ProvisionedFeed) ProvisionedUsers(ctx context.Context, workspaceID int64, email string, offset, limit int) (ProvisionedPage, error) {
	s := f.svc
	count, list, args := countProvisioned, listProvisioned, []any{workspaceID, f.source}
	if email != "" {
		normalized, _ := normalizeEmail(email)
		count, list = countProvisionedByEmail, listProvisionedByEmail
		args = append(args, normalized)
	}
	var page ProvisionedPage
	if err := s.db.QueryRowContext(ctx, count, args...).Scan(&page.Total); err != nil {
		return page, err
	}
	if limit <= 0 {
		return page, nil
	}
	rows, err := s.db.QueryContext(ctx, list, append(args, limit, offset)...)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		p, err := scanProvisioned(rows)
		if err != nil {
			return page, err
		}
		page.Users = append(page.Users, p)
	}
	return page, rows.Err()
}

type directoryState struct {
	known  bool
	listed bool
	member bool
	manual bool
}

func directoryStateOf(ctx context.Context, tx *sql.Tx, workspaceID, userID int64) (directoryState, error) {
	var st directoryState
	err := tx.QueryRowContext(ctx, `SELECT
		EXISTS (SELECT 1 FROM scim_users WHERE workspace_id = ? AND user_id = ?),
		EXISTS (SELECT 1 FROM scim_users WHERE workspace_id = ? AND user_id = ? AND deleted_at IS NULL),
		EXISTS (SELECT 1 FROM memberships WHERE workspace_id = ? AND user_id = ?),
		EXISTS (SELECT 1 FROM memberships WHERE workspace_id = ? AND user_id = ? AND source = 'manual')`,
		workspaceID, userID, workspaceID, userID, workspaceID, userID, workspaceID, userID).Scan(&st.known, &st.listed, &st.member, &st.manual)
	return st, err
}

func directoryRowIs(ctx context.Context, tx *sql.Tx, workspaceID, userID int64, source, issuer, externalID string) (bool, error) {
	var same bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM scim_users
		WHERE workspace_id = ? AND user_id = ? AND source = ? AND issuer = ? AND external_id = ?)`,
		workspaceID, userID, source, issuer, externalID).Scan(&same)
	return same, err
}

func cleanAttributes(email, name string) (string, string, error) {
	normalized, ok := normalizeEmail(email)
	if !ok {
		return "", "", ErrProvisionInvalid
	}
	name = ssoName(name, normalized)
	if !validName(name) {
		return "", "", ErrProvisionInvalid
	}
	return normalized, name, nil
}

type provisionOutcome struct {
	user     int64
	created  bool
	left     leftWorkspace
	hasLeft  bool
	disabled bool
}

func (s *Service) ProvisionUser(ctx context.Context, workspaceID int64, in ProvisionInput) (ProvisionedUser, bool, error) {
	return s.ProvisionedFeed(ProvisionedBySCIM).ProvisionUser(ctx, workspaceID, in)
}

func (f ProvisionedFeed) ProvisionUser(ctx context.Context, workspaceID int64, in ProvisionInput) (ProvisionedUser, bool, error) {
	s := f.svc
	ctx = audit.AsProvisioningClient(ctx)
	email, name, err := cleanAttributes(in.Email, in.Name)
	if err != nil {
		return ProvisionedUser{}, false, err
	}
	if in.Issuer == "" || in.ExternalID == "" || len(in.ExternalID) > maxSubject {
		return ProvisionedUser{}, false, ErrProvisionInvalid
	}
	var out provisionOutcome
	err = s.write(ctx, func(tx *sql.Tx) error {
		var err error
		out, err = s.provision(ctx, tx, workspaceID, f.source, in, email, name)
		return err
	})
	if err != nil {
		return ProvisionedUser{}, false, err
	}
	p, err := f.ProvisionedUser(ctx, workspaceID, out.user)
	return p, out.created, err
}

func (s *Service) provision(ctx context.Context, tx *sql.Tx, workspaceID int64, source string, in ProvisionInput, email, name string) (provisionOutcome, error) {
	var out provisionOutcome
	err := tx.QueryRowContext(ctx, `SELECT user_id FROM user_identities WHERE issuer = ? AND subject = ?`,
		in.Issuer, in.ExternalID).Scan(&out.user)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return s.provisionNew(ctx, tx, workspaceID, source, in, email, name)
	case err != nil:
		return out, err
	}
	st, err := directoryStateOf(ctx, tx, workspaceID, out.user)
	if err != nil {
		return out, err
	}
	same, err := directoryRowIs(ctx, tx, workspaceID, out.user, source, in.Issuer, in.ExternalID)
	if err != nil {
		return out, err
	}
	switch {
	case !st.known || !same || st.manual || (st.member && !st.listed):
		return out, ErrProvisionedExists
	case st.listed && (st.member || !in.Active):
		return out, nil
	}
	if in.Active {
		if err := s.reactivate(ctx, tx, workspaceID, out.user); err != nil {
			return out, err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE scim_users SET deleted_at = NULL WHERE workspace_id = ? AND user_id = ?`,
		workspaceID, out.user); err != nil {
		return out, err
	}
	action := audit.SCIMUserEnabled
	if !st.listed {
		action = audit.SCIMUserCreated
		out.created = true
	}
	return out, audit.Record(ctx, tx, audit.Event{Workspace: workspaceID, Action: action, TargetType: audit.TargetUser, Target: out.user})
}

func (s *Service) provisionNew(ctx context.Context, tx *sql.Tx, workspaceID int64, source string, in ProvisionInput, email, name string) (provisionOutcome, error) {
	var taken bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE email = ?)`, email).Scan(&taken); err != nil {
		return provisionOutcome{}, err
	}
	if taken {
		return provisionOutcome{}, ErrProvisionedExists
	}
	if reserved, err := s.emailInvitedElsewhere(ctx, tx, workspaceID, email); err != nil {
		return provisionOutcome{}, err
	} else if reserved {
		return provisionOutcome{}, ErrProvisionedExists
	}
	u, err := insertUser(ctx, tx, email, name, "")
	if err != nil {
		return provisionOutcome{}, err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO user_identities (issuer, subject, user_id) VALUES (?, ?, ?)`,
		in.Issuer, in.ExternalID, u.ID); err != nil {
		return provisionOutcome{}, err
	}
	if in.Active {
		if _, err := s.addMember(ctx, tx, workspaceID, u.ID, RoleMember, sourceSCIM); err != nil {
			return provisionOutcome{}, err
		}
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO scim_users (workspace_id, user_id, issuer, external_id, source) VALUES (?, ?, ?, ?, ?)`,
		workspaceID, u.ID, in.Issuer, in.ExternalID, source); err != nil {
		return provisionOutcome{}, err
	}
	err = audit.Record(ctx, tx, audit.Event{Workspace: workspaceID, Action: audit.SCIMUserCreated, TargetType: audit.TargetUser, Target: u.ID})
	return provisionOutcome{user: u.ID, created: true}, err
}

func (s *Service) emailInvitedElsewhere(ctx context.Context, tx *sql.Tx, workspaceID int64, email string) (bool, error) {
	var reserved bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM invites
		WHERE email = ? AND workspace_id <> ? AND accepted_at IS NULL AND expires_at > ?)`,
		email, workspaceID, stamp(s.now())).Scan(&reserved)
	return reserved, err
}

func (s *Service) reactivate(ctx context.Context, tx *sql.Tx, workspaceID, userID int64) error {
	if pending, err := isDeleting(ctx, tx, userID); err != nil {
		return err
	} else if pending {
		return errDeletionPending
	}
	if _, err := s.addMember(ctx, tx, workspaceID, userID, RoleMember, sourceSCIM); err != nil {
		return err
	}
	if err := s.enableProvisioned(ctx, tx, workspaceID, userID); err != nil {
		return err
	}
	for _, h := range s.activatedHooks {
		if err := h(ctx, tx, workspaceID, userID); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) enableProvisioned(ctx context.Context, tx *sql.Tx, workspaceID, userID int64) error {
	res, err := tx.ExecContext(ctx, `UPDATE users SET disabled_at = NULL, disabled_by_directory = NULL
		WHERE id = ? AND disabled_at IS NOT NULL AND disabled_by_directory = ?`, userID, workspaceID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return err
	}
	for _, h := range s.enabledHooks {
		if err := h(ctx, tx, userID); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) UpdateProvisionedUser(ctx context.Context, workspaceID, userID int64, change ProvisionChange) (ProvisionedUser, error) {
	return s.ProvisionedFeed(ProvisionedBySCIM).UpdateProvisionedUser(ctx, workspaceID, userID, change)
}

func (f ProvisionedFeed) UpdateProvisionedUser(ctx context.Context, workspaceID, userID int64, change ProvisionChange) (ProvisionedUser, error) {
	s := f.svc
	ctx = audit.AsProvisioningClient(ctx)
	var out provisionOutcome
	err := s.write(ctx, func(tx *sql.Tx) error {
		if _, err := provisionedUser(ctx, tx, workspaceID, f.source, userID); err != nil {
			return err
		}
		if err := s.changeAttributes(ctx, tx, workspaceID, userID, change); err != nil {
			return err
		}
		if change.Active == nil {
			return nil
		}
		var err error
		if *change.Active {
			err = s.activate(ctx, tx, workspaceID, userID)
		} else {
			out, err = s.deactivate(ctx, tx, workspaceID, userID)
		}
		return err
	})
	if errors.Is(err, errLastAdmin) {
		s.refuseLastAdmin(ctx, workspaceID, userID)
	}
	if err != nil {
		return ProvisionedUser{}, err
	}
	s.afterLeaving(out, userID)
	return f.ProvisionedUser(ctx, workspaceID, userID)
}

func (s *Service) changeAttributes(ctx context.Context, tx *sql.Tx, workspaceID, userID int64, change ProvisionChange) error {
	if change.Email == nil && change.Name == nil {
		return nil
	}
	var elsewhere bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM memberships WHERE user_id = ? AND workspace_id <> ?)`,
		userID, workspaceID).Scan(&elsewhere); err != nil {
		return err
	}
	if elsewhere {
		return nil
	}
	var email, name string
	if err := tx.QueryRowContext(ctx, `SELECT email, name FROM users WHERE id = ?`, userID).Scan(&email, &name); err != nil {
		return err
	}
	var fields []string
	if change.Email != nil {
		normalized, ok := normalizeEmail(*change.Email)
		if !ok {
			return ErrProvisionInvalid
		}
		if normalized != email {
			var taken bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM users WHERE email = ? AND id <> ?)`, normalized, userID).Scan(&taken); err != nil {
				return err
			}
			if taken {
				return ErrProvisionedExists
			}
			if reserved, err := s.emailInvitedElsewhere(ctx, tx, workspaceID, normalized); err != nil {
				return err
			} else if reserved {
				return ErrProvisionedExists
			}
			email = normalized
			fields = append(fields, "email")
		}
	}
	if change.Name != nil {
		cleaned := ssoName(*change.Name, email)
		if !validName(cleaned) {
			return ErrProvisionInvalid
		}
		if cleaned != name {
			name = cleaned
			fields = append(fields, "name")
		}
	}
	if len(fields) == 0 {
		return nil
	}
	if _, err := tx.ExecContext(ctx, `UPDATE users SET email = ?, name = ? WHERE id = ?`, email, name, userID); err != nil {
		return err
	}
	slices.Sort(fields)
	return audit.Record(ctx, tx, audit.Event{Workspace: workspaceID, Action: audit.SCIMUserUpdated,
		TargetType: audit.TargetUser, Target: userID, Details: audit.Details{"fields": fields}})
}

func (s *Service) activate(ctx context.Context, tx *sql.Tx, workspaceID, userID int64) error {
	st, err := directoryStateOf(ctx, tx, workspaceID, userID)
	if err != nil {
		return err
	}
	var off bool
	if err := tx.QueryRowContext(ctx, `SELECT disabled_at IS NOT NULL AND disabled_by_directory IS ? FROM users WHERE id = ?`, workspaceID, userID).Scan(&off); err != nil {
		return err
	}
	if st.member && !off {
		return nil
	}
	if err := s.reactivate(ctx, tx, workspaceID, userID); err != nil {
		return err
	}
	return audit.Record(ctx, tx, audit.Event{Workspace: workspaceID, Action: audit.SCIMUserEnabled, TargetType: audit.TargetUser, Target: userID})
}

func (s *Service) deactivate(ctx context.Context, tx *sql.Tx, workspaceID, userID int64) (provisionOutcome, error) {
	out := provisionOutcome{user: userID}
	st, err := directoryStateOf(ctx, tx, workspaceID, userID)
	if err != nil || !st.member {
		return out, err
	}
	var manual int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM space_members sm JOIN spaces sp ON sp.id = sm.space_id
		WHERE sp.workspace_id = ? AND sm.user_id = ? AND sm.source = 'manual'`, workspaceID, userID).Scan(&manual); err != nil {
		return out, err
	}
	if out.left, err = leaveWorkspace(ctx, tx, workspaceID, userID); err != nil {
		return out, err
	}
	out.hasLeft = true
	var others int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM memberships WHERE user_id = ?`, userID).Scan(&others); err != nil {
		return out, err
	}
	var logins int64
	if others == 0 {
		if pending, err := isDeleting(ctx, tx, userID); err != nil {
			return out, err
		} else if !pending {
			if out.disabled, logins, err = s.endAccount(ctx, tx, userID, nil, workspaceID); err != nil {
				return out, err
			}
		}
	}
	if err := out.left.record(ctx, tx, workspaceID, userID); err != nil {
		return out, err
	}
	return out, audit.Record(ctx, tx, audit.Event{Workspace: workspaceID, Action: audit.SCIMUserRemoved,
		TargetType: audit.TargetUser, Target: userID, Details: audit.Details{
			"account_disabled": out.disabled, "logins_ended": logins, "manual_spaces_removed": manual}})
}

func (s *Service) RemoveProvisionedUser(ctx context.Context, workspaceID, userID int64) error {
	return s.ProvisionedFeed(ProvisionedBySCIM).RemoveProvisionedUser(ctx, workspaceID, userID)
}

func (f ProvisionedFeed) RemoveProvisionedUser(ctx context.Context, workspaceID, userID int64) error {
	s := f.svc
	ctx = audit.AsProvisioningClient(ctx)
	var out provisionOutcome
	err := s.write(ctx, func(tx *sql.Tx) error {
		if _, err := provisionedUser(ctx, tx, workspaceID, f.source, userID); err != nil {
			return err
		}
		var err error
		if out, err = s.deactivate(ctx, tx, workspaceID, userID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE scim_users SET deleted_at = ? WHERE workspace_id = ? AND user_id = ?`,
			stamp(s.now()), workspaceID, userID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM scim_group_members WHERE user_id = ?
			AND group_id IN (SELECT id FROM scim_groups WHERE workspace_id = ?)`, userID, workspaceID); err != nil {
			return err
		}
		if out.hasLeft {
			return nil
		}
		return audit.Record(ctx, tx, audit.Event{Workspace: workspaceID, Action: audit.SCIMUserRemoved,
			TargetType: audit.TargetUser, Target: userID, Details: audit.Details{
				"account_disabled": false, "logins_ended": 0, "manual_spaces_removed": 0}})
	})
	if errors.Is(err, errLastAdmin) {
		s.refuseLastAdmin(ctx, workspaceID, userID)
	}
	if err == nil {
		s.afterLeaving(out, userID)
	}
	return err
}

func (s *Service) refuseLastAdmin(ctx context.Context, workspaceID, userID int64) {
	audit.Log(ctx, s.db, audit.Event{Workspace: workspaceID, Action: audit.SCIMSyncRefused,
		TargetType: audit.TargetUser, Target: userID, Details: audit.Details{"reason": "last_admin"}})
}

func (s *Service) afterLeaving(out provisionOutcome, userID int64) {
	if !out.hasLeft {
		return
	}
	s.nodesEnded(out.left.nodes)
	s.membershipRemoved(userID)
	if out.disabled {
		s.endLive(userID, "")
		s.accountEnded(userID)
	}
}

func (s *Service) AdoptMember(ctx context.Context, workspaceID, admin, userID int64, issuer, externalID string) error {
	if issuer == "" || externalID == "" || len(externalID) > maxSubject {
		return ErrProvisionInvalid
	}
	return s.write(ctx, func(tx *sql.Tx) error {
		if err := EnsureActorEnabled(ctx, tx); err != nil {
			return err
		}
		if role, member, err := MemberRole(ctx, tx, workspaceID, admin); err != nil {
			return err
		} else if !member || role != RoleAdmin {
			return ErrNotAdmin
		}
		if _, err := roleIn(ctx, tx, workspaceID, userID); errors.Is(err, errNotFound) {
			return ErrProvisionedNotFound
		} else if err != nil {
			return err
		}
		if all, err := administersAll(ctx, tx, admin, userID); err != nil {
			return err
		} else if !all {
			return ErrAdoptElsewhere
		}
		st, err := directoryStateOf(ctx, tx, workspaceID, userID)
		if err != nil {
			return err
		}
		if st.listed && !st.manual {
			same, err := directoryRowIs(ctx, tx, workspaceID, userID, ProvisionedBySCIM, issuer, externalID)
			if err != nil {
				return err
			}
			if !same {
				return ErrProvisionedExists
			}
			return nil
		}
		var other bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM user_identities
			WHERE user_id = ? AND NOT (issuer = ? AND subject = ?))`, userID, issuer, externalID).Scan(&other); err != nil {
			return err
		}
		if other {
			return ErrProvisionedExists
		}
		var bound int64
		err = tx.QueryRowContext(ctx, `SELECT user_id FROM user_identities WHERE issuer = ? AND subject = ?`, issuer, externalID).Scan(&bound)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			if _, err := tx.ExecContext(ctx, `INSERT INTO user_identities (issuer, subject, user_id) VALUES (?, ?, ?)`, issuer, externalID, userID); err != nil {
				return err
			}
		case err != nil:
			return err
		case bound != userID:
			return ErrProvisionedExists
		}
		if _, err := tx.ExecContext(ctx, `UPDATE memberships SET source = 'scim' WHERE workspace_id = ? AND user_id = ?`, workspaceID, userID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO scim_users (workspace_id, user_id, issuer, external_id, source) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (workspace_id, user_id) DO UPDATE SET issuer = excluded.issuer, external_id = excluded.external_id,
				source = excluded.source, deleted_at = NULL`,
			workspaceID, userID, issuer, externalID, ProvisionedBySCIM); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Workspace: workspaceID, Action: audit.SCIMUserAdopted, TargetType: audit.TargetUser, Target: userID})
	})
}

func (s *Service) SSOIssuers() []string {
	var issuers []string
	for _, c := range s.sso.providers {
		if !slices.Contains(issuers, c.cfg.Issuer) {
			issuers = append(issuers, c.cfg.Issuer)
		}
	}
	return issuers
}
