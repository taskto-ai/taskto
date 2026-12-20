package audit

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"slices"
	"sync"
	"time"

	"taskto.ai/taskto/internal/db"
)

const (
	Table            = "audit_events"
	mirrorMessage    = "audit"
	mirrorTries      = 40
	mirrorRetryAfter = 25 * time.Millisecond
)

type Mirror struct {
	db     *sql.DB
	log    *slog.Logger
	mu     sync.Mutex
	queue  []int64
	wake   chan struct{}
	closed bool
	done   chan struct{}
}

func NewObserver() *db.InsertObserver {
	return db.NewInsertObserver(Table)
}

func StartMirror(sqlDB *sql.DB, observer *db.InsertObserver, out io.Writer) *Mirror {
	handler := slog.NewJSONHandler(out, &slog.HandlerOptions{ReplaceAttr: func(groups []string, a slog.Attr) slog.Attr {
		if len(groups) == 0 && (a.Key == slog.TimeKey || a.Key == slog.LevelKey) {
			return slog.Attr{}
		}
		return a
	}})
	m := &Mirror{db: sqlDB, log: slog.New(handler), wake: make(chan struct{}, 1), done: make(chan struct{})}
	observer.Notify(m.enqueue)
	go m.run()
	return m
}

func (m *Mirror) enqueue(ids []int64) {
	m.mu.Lock()
	if !m.closed {
		m.queue = append(m.queue, ids...)
	}
	m.mu.Unlock()
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

func (m *Mirror) Close() {
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
	select {
	case m.wake <- struct{}{}:
	default:
	}
	<-m.done
}

func (m *Mirror) run() {
	defer close(m.done)
	for {
		m.mu.Lock()
		batch, closed := m.queue, m.closed
		m.queue = nil
		m.mu.Unlock()
		slices.Sort(batch)
		for _, id := range batch {
			m.emit(id, closed)
		}
		if closed && len(batch) == 0 {
			return
		}
		if len(batch) == 0 {
			<-m.wake
		}
	}
}

func (m *Mirror) emit(id int64, final bool) {
	ctx := context.Background()
	for try := 1; ; try++ {
		e, found, err := m.read(ctx, id)
		switch {
		case err != nil:
			slog.Warn("audit: mirroring an event to standard output", "event", id, "err", err)
			return
		case found:
			m.write(ctx, e)
			return
		case final || try >= mirrorTries:
			return
		}
		time.Sleep(mirrorRetryAfter)
	}
}

func (m *Mirror) read(ctx context.Context, id int64) (Entry, bool, error) {
	rows, err := m.db.QueryContext(ctx, `SELECT `+rowColumns+` FROM audit_events WHERE id = ?`, id)
	if err != nil {
		return Entry{}, false, err
	}
	defer rows.Close()
	if !rows.Next() {
		return Entry{}, false, rows.Err()
	}
	row, err := scan(rows)
	if err != nil {
		return Entry{}, false, err
	}
	if err := rows.Close(); err != nil {
		return Entry{}, false, err
	}
	var workspace int64
	if row.WorkspaceID != nil {
		workspace = *row.WorkspaceID
	}
	names := resolver{ctx: ctx, db: m.db, workspace: workspace}
	e, err := names.entry(row)
	return e, err == nil, err
}

func (m *Mirror) write(ctx context.Context, e Entry) {
	attrs, err := fields(e)
	if err != nil {
		slog.Warn("audit: mirroring an event to standard output", "event", e.ID, "err", err)
		return
	}
	m.log.LogAttrs(ctx, slog.LevelInfo, mirrorMessage, attrs...)
}

func fields(e Entry) ([]slog.Attr, error) {
	raw, err := json.Marshal(e)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil, errors.Join(err, errors.New("an entry is not an object"))
	}
	var attrs []slog.Attr
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return nil, err
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return nil, err
		}
		attrs = append(attrs, slog.Any(key.(string), value))
	}
	return attrs, nil
}
