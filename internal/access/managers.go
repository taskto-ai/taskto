package access

import (
	"context"
	"slices"
)

func (c *Checker) ManagesSpace(ctx context.Context, userID int64, sp Space) (bool, error) {
	if !sp.Access.Allows(Write) {
		return false, nil
	}
	if sp.Kind == Private {
		return sp.Role == RoleOwner, nil
	}
	return c.administers(ctx, userID, sp)
}

func (a AppAccess) ManagesData() bool {
	return slices.Contains(a.Roles, AppDataManager) && a.ModifyRecords == ScopeAll
}
