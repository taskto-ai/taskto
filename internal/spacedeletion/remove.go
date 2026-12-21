package spacedeletion

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"taskto.ai/taskto/internal/access"
)

type Guard func(ctx context.Context, tx *sql.Tx) error

var ErrFilesNotRemoved = errors.New("the space's files were not removed")

func (p *Purger) Remove(ctx context.Context, sp access.Space, guard Guard, deadline time.Time) (bool, error) {
	sp.Access = access.Write
	for _, b := range batches {
		for {
			if err := ctx.Err(); err != nil {
				return false, err
			}
			var n int64
			err := p.write(ctx, func(tx *sql.Tx) error {
				if err := guard(ctx, tx); err != nil {
					return err
				}
				var err error
				n, err = p.deleteBatch(ctx, tx, sp, b)
				return err
			})
			if err != nil {
				return false, fmt.Errorf("removing %s of space %d: %w", b.table, sp.ID, err)
			}
			if n < int64(p.o.Batch) {
				break
			}
			if time.Now().After(deadline) {
				return false, nil
			}
		}
	}
	if p.o.WorkingFolders != nil {
		if err := p.o.WorkingFolders.ReleaseSpace(ctx, sp.ID, sp.Generation); err != nil {
			return false, errors.Join(ErrFilesNotRemoved, err)
		}
	}
	if err := p.write(ctx, func(tx *sql.Tx) error { return guard(ctx, tx) }); err != nil {
		return false, err
	}
	if err := p.o.Knowledge.StashSpace(sp); err != nil {
		return false, errors.Join(ErrFilesNotRemoved, err)
	}
	err := p.write(ctx, func(tx *sql.Tx) error {
		if err := guard(ctx, tx); err != nil {
			return err
		}
		return deleteSpaceRows(ctx, tx, sp, false)
	})
	if err != nil {
		if uerr := p.o.Knowledge.UnstashSpace(sp); uerr != nil {
			slog.Warn("workspace deletion: a space's files were not brought back; it is tried again", "space", sp.ID, "err", uerr)
		}
		return false, err
	}
	if err := p.o.Knowledge.DropStashedSpace(sp); err != nil {
		return false, errors.Join(ErrFilesNotRemoved, err)
	}
	p.o.Knowledge.ForgetSpace(sp)
	return true, nil
}
