package quota

import (
	"context"
	"errors"
)

var errNoFiles = errors.New("no knowledge base to count")

type Totals struct {
	Versioned      int64
	Unversioned    int64
	Attachments    int64
	KnowledgeErr   error
	AttachmentsErr error
}

func (s *Service) WorkspaceTotals(ctx context.Context, workspaceID int64) Totals {
	var out Totals
	out.Versioned, out.Unversioned, out.KnowledgeErr = s.knowledgeTotals(ctx, workspaceID)
	out.Attachments, out.AttachmentsErr = s.attachmentTotal(ctx, workspaceID)
	return out
}

func (s *Service) knowledgeTotals(ctx context.Context, workspaceID int64) (versioned, unversioned int64, err error) {
	if s.files == nil {
		return 0, 0, errNoFiles
	}
	spaces, err := s.spaces(ctx, s.db, workspaceID)
	if err != nil {
		return 0, 0, err
	}
	for _, r := range spaces {
		if err := ctx.Err(); err != nil {
			return 0, 0, err
		}
		v, u, err := s.knowledge(workspaceID, r.id)
		if err != nil {
			return 0, 0, err
		}
		versioned += v
		unversioned += u
	}
	return versioned, unversioned, nil
}

func (s *Service) attachmentTotal(ctx context.Context, workspaceID int64) (int64, error) {
	photos, err := attachments(ctx, s.db, workspaceID)
	if err != nil {
		return 0, err
	}
	var total int64
	for _, n := range photos {
		total += n
	}
	return total, nil
}
