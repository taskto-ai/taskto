package notifications

import (
	"context"
	"database/sql"
	"errors"
	"strconv"

	"taskto.ai/taskto/internal/suspension"
)

func NoteFoundSignIn(ctx context.Context, tx *sql.Tx, user, found int64) error {
	var workspace int64
	err := tx.QueryRowContext(ctx, `SELECT m.workspace_id FROM memberships m
		WHERE m.user_id = ? AND `+suspension.NotSuspendedSQL(`m.workspace_id`)+`
		ORDER BY (SELECT max(c.updated_at) FROM conversations c WHERE c.workspace_id = m.workspace_id AND c.owner_id = m.user_id) DESC, m.workspace_id
		LIMIT 1`, user).Scan(&workspace)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return Add(ctx, tx, Notice{UserID: user, WorkspaceID: workspace, Kind: KindSignInFound,
		Ref: Ref{FoundSignIn: found}, DedupeKey: strconv.FormatInt(found, 10)})
}

func (r *reader) foundSignIn(ctx context.Context, n stored) (Target, bool, error) {
	var mine bool
	err := r.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM found_sign_ins WHERE id = ? AND user_id = ?)`,
		n.ref.FoundSignIn, r.userID).Scan(&mine)
	if err != nil || !mine {
		return Target{}, false, err
	}
	return Target{Section: "settings", Item: "sessions"}, true, nil
}
