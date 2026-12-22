package removals

import (
	"context"
	"database/sql"
	"log/slog"
	"time"
)

const (
	flushEvery   = 30 * time.Second
	compactEvery = 24 * time.Hour
)

func (r *Recorder) Start(ctx context.Context, sqlDB *sql.DB, dir string, a Appliers) (Result, error) {
	var res Result
	if dir != "" {
		installation, err := Installation(ctx, sqlDB)
		if err != nil {
			return res, err
		}
		counter, err := Counter(ctx, sqlDB)
		if err != nil {
			return res, err
		}
		l, c, err := Open(dir, installation, counter)
		if err != nil {
			return res, err
		}
		r.log = l
		if err := l.adopt(); err != nil {
			slog.Warn("removals log: couldn't record that the server took over a backup's copy; a restore goes on warning that removals may be missing (docs/install.md#restore-on-a-new-machine)", "err", err)
		}
		if c.Last() > counter {
			if res, err = Replay(ctx, sqlDB, c, a, false); err != nil {
				return res, err
			}
		}
	}
	close(r.ready)
	return res, r.Flush(ctx, sqlDB)
}

func (r *Recorder) Flush(ctx context.Context, sqlDB *sql.DB) error {
	found, err := pending(ctx, sqlDB)
	if err != nil || !found {
		return err
	}
	tx, err := sqlDB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (r *Recorder) Maintain(ctx context.Context, sqlDB *sql.DB, now func() time.Time) {
	flush := time.NewTicker(flushEvery)
	defer flush.Stop()
	compact := time.NewTicker(compactEvery)
	defer compact.Stop()
	r.compact(now())
	for {
		select {
		case <-ctx.Done():
			return
		case <-flush.C:
			if err := r.Flush(ctx, sqlDB); err != nil && ctx.Err() == nil {
				slog.Error("removals log: flushing the removals made outside a transaction", "err", err)
			}
		case <-compact.C:
			r.compact(now())
		}
	}
}

func (r *Recorder) compact(now time.Time) {
	if r.log == nil {
		return
	}
	n, err := r.log.Compact(now)
	if err != nil {
		slog.Error("removals log: dropping old records", "err", err)
		return
	}
	if n > 0 {
		slog.Info("removals log: dropped records older than the log keeps", "records", n)
	}
}

func (r *Recorder) Close() error {
	if r.log == nil {
		return nil
	}
	return r.log.Close()
}
