package auth

import (
	"context"
	"database/sql"
	"errors"

	"taskto.ai/taskto/internal/audit"
)

const maxOrganizationQuota = 1<<53 - 1

type OrganizationDefaults struct {
	StorageQuotaWorkspace int64  `json:"storage_quota_workspace"`
	StorageQuotaUser      int64  `json:"storage_quota_user"`
	WorkspaceCreation     string `json:"workspace_creation"`
}

type OrganizationDefaultsChange struct {
	StorageQuotaWorkspace *int64  `json:"storage_quota_workspace"`
	StorageQuotaUser      *int64  `json:"storage_quota_user"`
	WorkspaceCreation     *string `json:"workspace_creation"`
}

func (c OrganizationDefaultsChange) empty() bool {
	return c.StorageQuotaWorkspace == nil && c.StorageQuotaUser == nil && c.WorkspaceCreation == nil
}

func (c OrganizationDefaultsChange) invalidField() string {
	switch {
	case c.StorageQuotaWorkspace != nil && (*c.StorageQuotaWorkspace < 0 || *c.StorageQuotaWorkspace > maxOrganizationQuota):
		return "storage_quota_workspace"
	case c.StorageQuotaUser != nil && (*c.StorageQuotaUser < 0 || *c.StorageQuotaUser > maxOrganizationQuota):
		return "storage_quota_user"
	case c.WorkspaceCreation != nil && !validCreationMode(*c.WorkspaceCreation):
		return "workspace_creation"
	}
	return ""
}

func validCreationMode(mode string) bool {
	return mode == CreateByAnyone || mode == CreateByAdmins || mode == CreateByNobody
}

func creationRank(mode string) int {
	switch mode {
	case CreateByNobody:
		return 2
	case CreateByAdmins:
		return 1
	}
	return 0
}

func stricterCreationMode(a, b string) string {
	if creationRank(b) > creationRank(a) {
		return b
	}
	return a
}

func organizationDefaultsOf(ctx context.Context, q queryer, organizationID int64) (OrganizationDefaults, error) {
	d := OrganizationDefaults{WorkspaceCreation: CreateByAnyone}
	err := q.QueryRowContext(ctx, `SELECT storage_quota_workspace, storage_quota_user, workspace_creation
		FROM organization_defaults WHERE organization_id = ?`, organizationID).
		Scan(&d.StorageQuotaWorkspace, &d.StorageQuotaUser, &d.WorkspaceCreation)
	if errors.Is(err, sql.ErrNoRows) {
		return OrganizationDefaults{WorkspaceCreation: CreateByAnyone}, nil
	}
	return d, err
}

func organizationCreationMode(ctx context.Context, q queryer, userID int64) (string, error) {
	mode := CreateByAnyone
	err := q.QueryRowContext(ctx, `SELECT d.workspace_creation
		FROM organization_defaults d
		WHERE EXISTS (SELECT 1 FROM organization_workspaces ow
		              JOIN memberships m ON m.workspace_id = ow.workspace_id
		              WHERE ow.organization_id = d.organization_id AND m.user_id = ?)`, userID).Scan(&mode)
	if errors.Is(err, sql.ErrNoRows) {
		return CreateByAnyone, nil
	}
	return mode, err
}

func (s *Service) effectiveCreationMode(ctx context.Context, q queryer, userID int64) (string, error) {
	organization, err := organizationCreationMode(ctx, q, userID)
	if err != nil {
		return "", err
	}
	return stricterCreationMode(s.creationMode(), organization), nil
}

func (s *Service) changeOrganizationDefaults(ctx context.Context, change OrganizationDefaultsChange) error {
	return s.asOperator(ctx, func(tx *sql.Tx, actor, setup int64) error {
		o, err := organizationOf(ctx, tx)
		if err != nil {
			return err
		}
		current, err := organizationDefaultsOf(ctx, tx, o.ID)
		if err != nil {
			return err
		}
		next := current
		details := audit.Details{}
		var fields []string
		if v := change.StorageQuotaWorkspace; v != nil && *v != current.StorageQuotaWorkspace {
			next.StorageQuotaWorkspace = *v
			fields = append(fields, "storage_quota_workspace")
			details["storage_quota_workspace"] = *v
		}
		if v := change.StorageQuotaUser; v != nil && *v != current.StorageQuotaUser {
			next.StorageQuotaUser = *v
			fields = append(fields, "storage_quota_user")
			details["storage_quota_user"] = *v
		}
		if v := change.WorkspaceCreation; v != nil && *v != current.WorkspaceCreation {
			next.WorkspaceCreation = *v
			fields = append(fields, "workspace_creation")
			details["workspace_creation"] = *v
		}
		if len(fields) == 0 {
			return nil
		}
		details["fields"] = fields
		if _, err := tx.ExecContext(ctx, `INSERT INTO organization_defaults
			(organization_id, storage_quota_workspace, storage_quota_user, workspace_creation, updated_at, updated_by)
			VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT (organization_id) DO UPDATE SET
				storage_quota_workspace = excluded.storage_quota_workspace,
				storage_quota_user = excluded.storage_quota_user,
				workspace_creation = excluded.workspace_creation,
				updated_at = excluded.updated_at,
				updated_by = excluded.updated_by`,
			o.ID, next.StorageQuotaWorkspace, next.StorageQuotaUser, next.WorkspaceCreation, stamp(s.now()), actor); err != nil {
			return err
		}
		return audit.Record(ctx, tx, audit.Event{Workspace: setup, Action: audit.OrganizationDefaultsChanged,
			TargetType: audit.TargetOrganization, Target: o.ID, Details: details})
	})
}
