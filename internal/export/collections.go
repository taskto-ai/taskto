package export

import (
	"context"
	"errors"
	"fmt"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/recordstore"
)

type collectionsFile struct {
	Collections []recordstore.Exported `json:"collections"`
}

func (s *Service) WithRecords(store *recordstore.Service) *Service {
	s.records = store
	return s
}

func (ex *run) privateCollections(ctx context.Context) error {
	if ex.space == nil {
		return nil
	}
	return ex.collections(ctx, place{space: *ex.space})
}

func (ex *run) collections(ctx context.Context, p place) error {
	if ex.svc.records == nil {
		return nil
	}
	if err := ex.checkWho(ctx, p); err != nil {
		return err
	}
	cols, err := ex.svc.records.Export(ctx, ex.user.ID, p.space)
	if errors.Is(err, access.ErrNotFound) {
		return ex.lost(ctx, p, fmt.Errorf("reading record collections: %w", err))
	}
	if err != nil {
		return fmt.Errorf("reading record collections: %w", err)
	}
	if len(cols) == 0 {
		return nil
	}
	if err := ex.check(ctx, p); err != nil {
		return err
	}
	if err := ex.json(ex.names.claim(p.path("collections.json")...), collectionsFile{Collections: cols}); err != nil {
		return err
	}
	ex.mf.Counts["collections"] += len(cols)
	for _, c := range cols {
		ex.mf.Counts["collection_records"] += len(c.Records)
	}
	return nil
}
