package audit

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"sync"
	"time"
)

const (
	mirrorPrefix       = `{"msg":"audit",`
	mirrorBatch        = 500
	mirrorInterval     = 500 * time.Millisecond
	mirrorCloseTimeout = 5 * time.Second
)

type MirrorOption func(*Mirror)

func WithMirrorInterval(d time.Duration) MirrorOption {
	return func(m *Mirror) { m.interval = d }
}

func WithMirrorCloseTimeout(d time.Duration) MirrorOption {
	return func(m *Mirror) { m.closeTimeout = d }
}

type Mirror struct {
	db           *sql.DB
	out          io.Writer
	interval     time.Duration
	closeTimeout time.Duration
	cursor       int64
	failing      bool
	cancel       context.CancelFunc
	stop         chan struct{}
	done         chan struct{}
	once         sync.Once
}

func StartMirror(ctx context.Context, sqlDB *sql.DB, out io.Writer, opts ...MirrorOption) (*Mirror, error) {
	m := &Mirror{
		db:           sqlDB,
		out:          out,
		interval:     mirrorInterval,
		closeTimeout: mirrorCloseTimeout,
		stop:         make(chan struct{}),
		done:         make(chan struct{}),
	}
	for _, opt := range opts {
		opt(m)
	}
	if err := sqlDB.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM audit_events`).Scan(&m.cursor); err != nil {
		return nil, err
	}
	workCtx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	go m.run(workCtx)
	return m, nil
}

func (m *Mirror) Close() {
	m.once.Do(func() {
		close(m.stop)
		timer := time.NewTimer(m.closeTimeout)
		defer timer.Stop()
		select {
		case <-m.done:
		case <-timer.C:
			m.cancel()
			slog.Warn("audit: the mirror to standard output did not finish in time; lines may be missing")
		}
	})
}

func (m *Mirror) run(ctx context.Context) {
	defer close(m.done)
	defer m.cancel()
	ticker := time.NewTicker(m.interval)
	defer ticker.Stop()
	for {
		select {
		case <-m.stop:
			m.drain(ctx)
			return
		case <-ticker.C:
			m.drain(ctx)
		}
	}
}

func (m *Mirror) drain(ctx context.Context) {
	for {
		n, err := m.step(ctx)
		if err != nil {
			if !m.failing {
				slog.Warn("audit: mirroring events to standard output, will retry", "after_event", m.cursor, "err", err)
			}
			m.failing = true
			return
		}
		m.failing = false
		if n < mirrorBatch {
			return
		}
	}
}

func (m *Mirror) step(ctx context.Context) (int, error) {
	rows, err := m.db.QueryContext(ctx, `SELECT `+rowColumns+` FROM audit_events WHERE id > ? ORDER BY id LIMIT ?`, m.cursor, mirrorBatch)
	if err != nil {
		return 0, err
	}
	var batch []Row
	for rows.Next() {
		row, err := scan(rows)
		if err != nil {
			_ = rows.Close()
			return 0, err
		}
		batch = append(batch, row)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return 0, err
	}
	for _, row := range batch {
		if err := m.emit(ctx, row); err != nil {
			return 0, err
		}
		m.cursor = row.ID
	}
	return len(batch), nil
}

func (m *Mirror) emit(ctx context.Context, row Row) error {
	var workspace int64
	if row.WorkspaceID != nil {
		workspace = *row.WorkspaceID
	}
	names := resolver{ctx: ctx, db: m.db, workspace: workspace}
	e, err := names.entry(row)
	if err != nil {
		return err
	}
	line, err := mirrorLine(e)
	if err != nil {
		return err
	}
	_, err = m.out.Write(line)
	return err
}

func mirrorLine(e Entry) ([]byte, error) {
	raw, err := json.Marshal(e)
	if err != nil {
		return nil, err
	}
	if len(raw) < 3 || raw[0] != '{' {
		return nil, errors.New("an entry is not a JSON object")
	}
	line := make([]byte, 0, len(mirrorPrefix)+len(raw))
	line = append(line, mirrorPrefix...)
	line = append(line, raw[1:]...)
	return append(line, '\n'), nil
}
