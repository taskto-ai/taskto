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
	"taskto.ai/taskto/internal/readiness"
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

func startKnowledgeWarmUp(ctx context.Context, kb *knowledge.Store, list func(context.Context) ([]access.Space, error), wait time.Duration, ready *readiness.Tracker, retry readiness.Retry) (stop func() error) {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		err := retry.Do(ctx, func(ctx context.Context) error {
			return kb.WarmAll(ctx, knowledge.WarmUp{Spaces: list, RetryEvery: warmUpRetryEvery, Rounds: warmUpRounds})
		})
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			slog.Warn("counting the spaces' storage at start failed; each space is counted at its first change or read", "err", err)
		}
		ready.Done(readiness.KnowledgeCounters, err)
		if err != nil {
			return
		}
		if err := kb.WarmRecent(ctx, list); err != nil && ctx.Err() == nil {
			slog.Warn("reading the spaces' recent files at start failed; each space is read when its files are first asked for", "err", err)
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

func recoverWhiteboards(ctx context.Context, recoverBoards func(context.Context) error, ready *readiness.Tracker, retry readiness.Retry) {
	err := retry.Do(ctx, recoverBoards)
	if ctx.Err() != nil {
		return
	}
	if err != nil {
		slog.Warn("recovering the whiteboards with unsaved changes at start failed; each board is recovered when it is opened", "err", err)
	}
	ready.Done(readiness.WhiteboardRecovery, err)
}

type maintenance struct {
	ctx        context.Context
	cancel     context.CancelFunc
	report     *shutdownReport
	stopWarmUp func() error
	running    sync.WaitGroup
}

func newMaintenance(parent context.Context, report *shutdownReport, stopWarmUp func() error) *maintenance {
	ctx, cancel := context.WithCancel(parent)
	return &maintenance{ctx: ctx, cancel: cancel, report: report, stopWarmUp: stopWarmUp}
}

func (m *maintenance) run(fn func(ctx context.Context)) {
	m.running.Add(1)
	go func() {
		defer m.running.Done()
		fn(m.ctx)
	}()
}

func (m *maintenance) stop() {
	m.report.note("the knowledge base's storage count", m.stopWarmUp())
	m.cancel()
	m.running.Wait()
}
