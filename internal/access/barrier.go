package access

import "context"

// CopyBarrier serializes access changes through the short destination commit.
// The caller must release it before invoking callbacks or other database writes.
func (c *Checker) CopyBarrier(ctx context.Context, user int64, source, dest Space) (func(), error) {
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (func(), error) { _ = tx.Rollback(); return nil, err }
	src, err := c.CheckTx(ctx, tx, user, source.ID)
	if err != nil {
		return fail(err)
	}
	dst, err := c.CheckTx(ctx, tx, user, dest.ID)
	if err != nil {
		return fail(err)
	}
	if src.Generation != source.Generation || src.WorkspaceID != dest.WorkspaceID || src.Kind != Private || src.Role != RoleOwner || dst.Generation != dest.Generation || dst.WorkspaceID != dest.WorkspaceID || dst.Kind != Shared || !dst.Access.Allows(Write) {
		return fail(ErrNotFound)
	}
	return func() { _ = tx.Rollback() }, nil
}
