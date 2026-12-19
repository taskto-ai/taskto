package db_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/db"
)

type statements struct {
	mu   sync.Mutex
	seen []string
}

func (s *statements) record(query string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.seen = append(s.seen, strings.Join(strings.Fields(query), " "))
}

func (s *statements) list() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.seen)
}

func hookedDatabase(t *testing.T) (*sql.DB, *statements) {
	t.Helper()
	hooks := &db.Hooks{}
	log := &statements{}
	hooks.Observe(log.record)
	sqlDB, err := db.OpenHooked(t.Context(), filepath.Join(t.TempDir(), db.FileName), hooks)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	if _, err := sqlDB.ExecContext(t.Context(), `CREATE TABLE marks (v INTEGER)`); err != nil {
		t.Fatal(err)
	}
	return sqlDB, log
}

func synchronousOf(t *testing.T, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}) int {
	t.Helper()
	var level int
	if err := q.QueryRowContext(t.Context(), `PRAGMA synchronous`).Scan(&level); err != nil {
		t.Fatal(err)
	}
	return level
}

func TestADurableWriteCommitsWithTheFullSynchronousSettingAndRestoresIt(t *testing.T) {
	sqlDB, log := hookedDatabase(t)
	sqlDB.SetMaxOpenConns(1)
	if got := synchronousOf(t, sqlDB); got != 1 {
		t.Fatalf("the pool's synchronous setting = %d, want NORMAL (1)", got)
	}
	err := db.Durable(t.Context(), sqlDB, func(ctx context.Context, conn *sql.Conn) error {
		if got := synchronousOf(t, conn); got != 2 {
			t.Fatalf("the synchronous setting while writing = %d, want FULL (2)", got)
		}
		_, err := conn.ExecContext(ctx, `INSERT INTO marks (v) VALUES (1)`)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := synchronousOf(t, sqlDB); got != 1 {
		t.Fatalf("the pool's synchronous setting after the write = %d, want NORMAL (1)", got)
	}
	seen := log.list()
	full := slices.Index(seen, "PRAGMA synchronous = FULL")
	insert := slices.Index(seen, "INSERT INTO marks (v) VALUES (1)")
	normal := slices.Index(seen, "PRAGMA synchronous = NORMAL")
	if full < 0 || insert < full || normal < insert {
		t.Fatalf("statements = %q, want FULL before the write and NORMAL after it", seen)
	}
}

func TestADurableWriteThatFailsReturnsItsErrorAndRestoresTheSetting(t *testing.T) {
	sqlDB, _ := hookedDatabase(t)
	sqlDB.SetMaxOpenConns(1)
	boom := errors.New("the write failed")
	if err := db.Durable(t.Context(), sqlDB, func(context.Context, *sql.Conn) error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("Durable = %v, want the write's error", err)
	}
	if got := synchronousOf(t, sqlDB); got != 1 {
		t.Fatalf("the setting after a failed write = %d, want NORMAL (1)", got)
	}
}

func TestADurableWriteSurvivesTheCallersContextEndingAfterTheWrite(t *testing.T) {
	sqlDB, _ := hookedDatabase(t)
	sqlDB.SetMaxOpenConns(1)
	ctx, cancel := context.WithCancel(t.Context())
	err := db.Durable(ctx, sqlDB, func(ctx context.Context, conn *sql.Conn) error {
		_, err := conn.ExecContext(ctx, `INSERT INTO marks (v) VALUES (2)`)
		cancel()
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := synchronousOf(t, sqlDB); got != 1 {
		t.Fatalf("the setting after a cancelled context = %d, want NORMAL (1)", got)
	}
}

func poolIsUsableWithOneConnection(t *testing.T, sqlDB *sql.DB) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	conn, err := sqlDB.Conn(ctx)
	if err != nil {
		t.Fatalf("the pool's only connection was not given back: %v", err)
	}
	defer conn.Close()
	if got := synchronousOf(t, conn); got != 1 {
		t.Fatalf("the next user of the connection sees synchronous = %d, want NORMAL (1)", got)
	}
}

func TestADurableWriteThatPanicsGivesTheConnectionBackWithTheNormalSetting(t *testing.T) {
	sqlDB, _ := hookedDatabase(t)
	sqlDB.SetMaxOpenConns(1)
	func() {
		defer func() {
			if recover() == nil {
				t.Fatal("the panic did not reach the caller")
			}
		}()
		_ = db.Durable(t.Context(), sqlDB, func(context.Context, *sql.Conn) error { panic("the write panicked") })
	}()
	poolIsUsableWithOneConnection(t, sqlDB)
}
