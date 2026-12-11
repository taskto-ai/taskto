package quota

import (
	"context"
	"errors"

	"taskto.ai/taskto/internal/access"
)

var (
	errNoCounters = errors.New("the knowledge base keeps no counters to read")
	errNotCounted = errors.New("a space's counters are not kept yet")
	errBadFigure  = errors.New("a counter is negative or too large to add")
)

type Counters interface {
	Kept(sp access.Space) (versioned, unversioned int64, versionedErr, unversionedErr error, ok bool)
}

type Totals struct {
	Versioned      int64
	Unversioned    int64
	Attachments    int64
	VersionedErr   error
	UnversionedErr error
	AttachmentsErr error
}

func (s *Service) WorkspaceTotals(ctx context.Context, workspaceID int64) Totals {
	var out Totals
	out.Versioned, out.Unversioned, out.VersionedErr, out.UnversionedErr = s.knowledgeTotals(ctx, workspaceID)
	out.Attachments, out.AttachmentsErr = s.attachmentTotal(ctx, workspaceID)
	return out
}

func (s *Service) knowledgeTotals(ctx context.Context, workspaceID int64) (versioned, unversioned int64, versionedErr, unversionedErr error) {
	counters, ok := s.files.(Counters)
	if !ok {
		return 0, 0, errNoCounters, errNoCounters
	}
	spaces, err := s.spaces(ctx, s.db, workspaceID)
	if err != nil {
		return 0, 0, err, err
	}
	for _, r := range spaces {
		if err := ctx.Err(); err != nil {
			return 0, 0, err, err
		}
		v, u, vErr, uErr, kept := counters.Kept(access.Space{ID: r.id, WorkspaceID: workspaceID, Generation: r.generation})
		if !kept {
			vErr, uErr = errNotCounted, errNotCounted
		}
		if versionedErr == nil {
			if vErr != nil {
				versionedErr = vErr
			} else if versioned, ok = sum(versioned, v); !ok {
				versionedErr = errBadFigure
			}
		}
		if unversionedErr == nil {
			if uErr != nil {
				unversionedErr = uErr
			} else if unversioned, ok = sum(unversioned, u); !ok {
				unversionedErr = errBadFigure
			}
		}
	}
	if versionedErr != nil {
		versioned = 0
	}
	if unversionedErr != nil {
		unversioned = 0
	}
	return versioned, unversioned, versionedErr, unversionedErr
}

func (s *Service) attachmentTotal(ctx context.Context, workspaceID int64) (int64, error) {
	photos, err := attachments(ctx, s.db, workspaceID)
	if err != nil {
		return 0, err
	}
	var total int64
	for _, n := range photos {
		var ok bool
		if total, ok = sum(total, n); !ok {
			return 0, errBadFigure
		}
	}
	return total, nil
}

func sum(a, b int64) (int64, bool) {
	if a < 0 || b < 0 || a > 1<<62-b {
		return 0, false
	}
	return a + b, true
}
