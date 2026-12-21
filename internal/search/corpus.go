package search

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

type CorpusFullError struct {
	Limit   int
	Skipped int
}

func (e *CorpusFullError) Error() string {
	return fmt.Sprintf("search: the index holds its limit of %d documents, so %d new documents are left out of it", e.Limit, e.Skipped)
}

func asCorpusFull(err error) (*CorpusFullError, bool) {
	var full *CorpusFullError
	return full, errors.As(err, &full)
}

func (x *Index) SetMaxDocuments(n int) { x.maxDocuments.Store(int64(max(n, 0))) }

func (x *Index) MaxDocuments() int { return int(x.maxDocuments.Load()) }

type corpusRoom struct {
	limit   int64
	room    int64
	skipped int
}

func (x *Index) corpusRoom(ctx context.Context, tx *sql.Tx) (*corpusRoom, error) {
	limit := x.maxDocuments.Load()
	if limit == 0 {
		return &corpusRoom{}, nil
	}
	var held int64
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM search_docs`).Scan(&held); err != nil {
		return nil, err
	}
	return &corpusRoom{limit: limit, room: max(limit-held, 0)}, nil
}

func (c *corpusRoom) admits(known bool, d doc) bool {
	if c.limit == 0 || known || d.version == "" {
		return true
	}
	if c.room == 0 {
		c.skipped++
		return false
	}
	c.room--
	return true
}
