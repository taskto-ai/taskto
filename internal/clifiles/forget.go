package clifiles

import (
	"context"
	"encoding/json"
	"maps"
	"slices"
	"time"
)

const forgetBatch = 500

func (s *Service) ForgetDeleted(ctx context.Context, _ time.Time) error {
	var deleted []int64
	for ids := range slices.Chunk(s.remembered(), forgetBatch) {
		gone, err := s.deletedAmong(ctx, ids)
		if err != nil {
			return err
		}
		deleted = append(deleted, gone...)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range deleted {
		delete(s.untold, id)
		delete(s.given, id)
		delete(s.locks, id)
	}
	return nil
}

func (s *Service) remembered() []int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := slices.AppendSeq(slices.Collect(maps.Keys(s.locks)), maps.Keys(s.untold))
	ids = slices.AppendSeq(ids, maps.Keys(s.given))
	slices.Sort(ids)
	return slices.Compact(ids)
}

func (s *Service) deletedAmong(ctx context.Context, ids []int64) ([]int64, error) {
	list, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := s.o.DB.QueryContext(ctx, `SELECT j.value FROM json_each(?) j
		WHERE NOT EXISTS (SELECT 1 FROM conversations c WHERE c.id = j.value)`, string(list))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var gone []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		gone = append(gone, id)
	}
	return gone, rows.Err()
}
