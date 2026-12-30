package starterpacks

import (
	"context"
	"database/sql"
	"errors"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/apps"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/suspension"
)

var (
	errNotAdmin     = errors.New("the applying account is no longer an admin of the workspace")
	errClosing      = errors.New("the workspace has a deletion pending")
	errSpaceChanged = errors.New("the space is not the one the pack made")
	errHeld         = errors.New("the item is already in the ledger")
)

type appInstall struct {
	at    int
	item  Item
	space ledgerEntry
	board *ledgerEntry
}

func (s *Service) appInstall(at int, it Item, ledger map[string]ledgerEntry) appInstall {
	w := appInstall{at: at, item: it, space: ledger[it.Parent]}
	if it.App != nil && it.App.NeedsBoard && len(it.Needs) > 1 {
		b := ledger[it.Needs[1]]
		w.board = &b
	}
	return w
}

func (s *Service) installApp(ctx context.Context, caller, workspace, application int64, pack, locale string, w appInstall) ItemResult {
	out := ItemResult{Key: w.item.Key, Kind: KindApp, State: StateRefused, Reason: ReasonNotWritable}
	reason, err := s.mayStillWrite(ctx, caller, workspace)
	if err != nil {
		return refuseApp(out, err)
	}
	if reason != "" {
		out.Reason = reason
		return out
	}
	sp, err := s.access.Check(ctx, caller, w.space.object)
	if errors.Is(err, access.ErrNotFound) {
		return out
	}
	if err != nil {
		return refuseApp(out, err)
	}
	if sp.WorkspaceID != workspace || sp.Kind != access.Shared || sp.Generation != w.space.generation.Int64 || sp.ArchivedAt != nil || !sp.Access.Allows(access.Write) {
		return out
	}
	in := apps.Install{Name: w.item.Name, Locale: locale}
	if w.board != nil {
		in.Board = &apps.BoardRef{SpaceID: w.space.object, BoardID: w.board.object}
	}
	entry := ledgerEntry{kind: KindApp, generation: w.space.generation}
	_, err = s.apps.InstallBundled(ctx, sp, caller, w.item.Template, w.item.TemplateVersion, in, func(ctx context.Context, tx *sql.Tx, appID int64) error {
		entry.object = appID
		return s.ledgerApp(ctx, tx, caller, workspace, application, pack, w, entry)
	})
	switch {
	case err == nil:
		out.State, out.Reason = StateCreated, ""
		return out
	case errors.Is(err, errHeld):
		out.State, out.Reason = StateApplied, ""
		return out
	}
	return refuseApp(out, err)
}

func (s *Service) ledgerApp(ctx context.Context, tx *sql.Tx, caller, workspace, application int64, pack string, w appInstall, entry ledgerEntry) error {
	if s.inInstall != nil {
		if err := s.inInstall(ctx, tx, w.item); err != nil {
			return err
		}
	}
	role, member, err := auth.MemberRole(ctx, tx, workspace, caller)
	if err != nil {
		return err
	}
	if !member || role != auth.RoleAdmin {
		return errNotAdmin
	}
	closing, err := suspension.Is(ctx, tx, workspace)
	if err != nil {
		return err
	}
	if closing {
		return errClosing
	}
	var live bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM spaces WHERE id = ? AND workspace_id = ? AND generation = ? AND kind = 'shared' AND archived_at IS NULL)`,
		w.space.object, workspace, w.space.generation.Int64).Scan(&live); err != nil {
		return err
	}
	if !live {
		return errSpaceChanged
	}
	if w.board != nil {
		var boardLive bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM boards b JOIN spaces s ON s.id = b.space_id
			WHERE b.id = ? AND b.kind = 'team' AND b.archived_at IS NULL AND s.id = ? AND s.workspace_id = ? AND s.generation = ? AND s.archived_at IS NULL)`,
			w.board.object, w.space.object, workspace, w.space.generation.Int64).Scan(&boardLive); err != nil {
			return err
		}
		if !boardLive {
			return errSpaceChanged
		}
	}
	var held bool
	if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM starter_pack_items WHERE workspace_id = ? AND pack_id = ? AND item_key = ?)`,
		workspace, pack, w.item.Key).Scan(&held); err != nil {
		return err
	}
	if held {
		return errHeld
	}
	if s.afterObject != nil {
		if err := s.afterObject(w.item); err != nil {
			return err
		}
	}
	return insertItem(ctx, tx, workspace, pack, w.item.Key, application, entry, s.now())
}

func refuseApp(out ItemResult, err error) ItemResult {
	out.State = StateRefused
	switch {
	case errors.Is(err, errClosing), errors.Is(err, access.ErrSuspended):
		out.Reason = ReasonWorkspaceClosing
	case errors.Is(err, errNotAdmin), errors.Is(err, errSpaceChanged), errors.Is(err, access.ErrDisabled),
		errors.Is(err, apps.ErrNotFound), errors.Is(err, apps.ErrReadOnly), errors.Is(err, apps.ErrForbidden), errors.Is(err, access.ErrNotFound):
		out.Reason = ReasonNotWritable
	case errors.Is(err, apps.ErrFull):
		out.Reason, out.Code = ReasonLimit, apierr.CodeTooManyApps
	case errors.Is(err, apps.ErrInvalid):
		out.Reason = ReasonWriteRefused
	default:
		out.Reason = ReasonWriteFailed
	}
	return out
}
