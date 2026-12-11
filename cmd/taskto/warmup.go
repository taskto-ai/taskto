package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/drain"
	"taskto.ai/taskto/internal/knowledge"
)

const (
	warmUpRetryEvery = 2 * time.Second
	warmUpRounds     = 5
)

func allSpaces(db *sql.DB) func(ctx context.Context) ([]access.Space, error) {
	return func(ctx context.Context) ([]access.Space, error) {
		rows, err := db.QueryContext(ctx, `SELECT id, workspace_id, generation, kind FROM spaces ORDER BY id`)
		if err != nil {
			return nil, err
		}
		var spaces []access.Space
		for rows.Next() {
			sp := access.Space{Access: access.Read}
			if err := rows.Scan(&sp.ID, &sp.WorkspaceID, &sp.Generation, &sp.Kind); err != nil {
				_ = rows.Close()
				return nil, err
			}
			spaces = append(spaces, sp)
		}
		return spaces, errors.Join(rows.Err(), rows.Close())
	}
}

func startKnowledgeWarmUp(ctx context.Context, kb *knowledge.Store, list func(context.Context) ([]access.Space, error), wait time.Duration) (stop func() error) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		err := kb.WarmAll(ctx, knowledge.WarmUp{Spaces: list, RetryEvery: warmUpRetryEvery, Rounds: warmUpRounds})
		if err != nil && ctx.Err() == nil {
			slog.Warn("counting the spaces' storage at start failed; each space is counted at its first change or read", "err", err)
		}
	}()
	var once sync.Once
	return func() (result error) {
		once.Do(func() {
			cancel()
			timer := time.NewTimer(wait)
			defer timer.Stop()
			select {
			case <-done:
			case <-timer.C:
				result = fmt.Errorf("%w: the storage count of a space did not end within %s", drain.ErrBusy, wait)
			}
		})
		return result
	}
}

func stopMaintenance(report *shutdownReport, stopWarmUp func() error, cancelMaintenance context.CancelFunc, maintaining *sync.WaitGroup) {
	report.note("the knowledge base's storage count", stopWarmUp())
	cancelMaintenance()
	maintaining.Wait()
}
