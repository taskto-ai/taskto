package galleryreview

import (
	"context"
	"database/sql"
	"fmt"

	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/notifications"
)

const MaxPending = 5

const (
	Pending  = "pending"
	Approved = "approved"
	Refused  = "refused"
)

func Operator(ctx context.Context, tx *sql.Tx, workspace, user int64) (bool, error) {
	role, member, err := auth.MemberRole(ctx, tx, workspace, user)
	if err != nil || !member || role != auth.RoleAdmin {
		return false, err
	}
	return auth.IsOperatorIn(ctx, tx, user)
}

func Decide(ctx context.Context, tx *sql.Tx, workspace, reviewer, id int64, kind, state, message string) error {
	ok, err := Operator(ctx, tx, workspace, reviewer)
	if err != nil {
		return err
	}
	if !ok || (state != Approved && state != Refused) {
		return sql.ErrNoRows
	}
	var author int64
	err = tx.QueryRowContext(ctx, `UPDATE gallery_reviews SET state=?,message=?,reviewer=?
 WHERE workspace_id=? AND id=? AND kind=? AND author<>? AND state='pending' RETURNING author`, state, message, reviewer, workspace, id, kind, reviewer).Scan(&author)
	if err != nil {
		return err
	}
	if err := audit.Record(ctx, tx, audit.Event{Workspace: workspace, Actor: reviewer, Action: audit.GalleryReviewed, TargetType: audit.TargetWorkspace, Target: workspace, Details: audit.Details{"submission": id, "decision": state}}); err != nil {
		return err
	}
	return notifications.Add(ctx, tx, notifications.Notice{UserID: author, WorkspaceID: workspace, Kind: notifications.KindGalleryReviewed, Ref: notifications.Ref{Submission: id}, DedupeKey: fmt.Sprint(id)})
}
