//go:build unix

package cliaccounts

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
)

type sessionWriteBlocker struct {
	t      *testing.T
	other  *sql.DB
	mu     sync.Mutex
	seen   int
	holder *sql.Tx
}

func (b *sessionWriteBlocker) observe(query string) {
	if !strings.Contains(query, "INSERT INTO cli_sessions") {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.seen++
	switch b.seen {
	case 1:
		tx, err := b.other.BeginTx(context.Background(), nil)
		if err != nil {
			b.t.Error(err)
			return
		}
		if _, err := tx.Exec(`INSERT INTO workspaces (name) VALUES ('Held')`); err != nil {
			b.t.Error(err)
		}
		b.holder = tx
	case 2:
		if b.holder != nil {
			_ = b.holder.Rollback()
		}
	}
}

func (b *sessionWriteBlocker) writes() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.seen
}

func TestATurnStartWaitsOutABusyDatabaseInsteadOfFailing(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	other := openData(t, dir)
	hooks := &db.Hooks{}
	hooked, err := db.OpenHooked(ctx, filepath.Join(dir, db.FileName), hooks)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = hooked.Close() })
	e := turnEnvOf(t, newEnvOn(t, dir, hooked, LocalUnsafe, nil))
	e.owner.connect(cliworker.Claude)
	conv := e.conversation(e.owner)
	blocker := &sessionWriteBlocker{t: t, other: other}
	hooks.Observe(blocker.observe)

	events := e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})

	if d := done(events); d.Status != cliworker.StatusOK || d.Text != "echo: hello" {
		t.Fatalf("done = %+v", d)
	}
	if blocker.writes() < 2 {
		t.Fatalf("the session write ran %d times: the busy database was never met", blocker.writes())
	}
	if e.sessionOf(conv, "claude") == "" {
		t.Fatal("no session recorded")
	}
}

func busyError(t *testing.T) error {
	t.Helper()
	ctx := context.Background()
	impatient, err := db.OpenWithBusyWait(ctx, filepath.Join(t.TempDir(), db.FileName), time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = impatient.Close() }()
	var holder *sql.Tx
	dbtest.Apart(func() { holder, err = impatient.BeginTx(ctx, nil) })
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Rollback() }()
	_, err = impatient.ExecContext(ctx, `CREATE TABLE t (id INTEGER)`)
	if !db.IsBusy(err) {
		t.Fatalf("a write beside an open write transaction = %v, want busy", err)
	}
	return err
}

func TestABusyWriteIsTriedAgainOnlyWhileItIsBusyAndWanted(t *testing.T) {
	busy, other := busyError(t), errors.New("constraint failed")
	for _, c := range []struct {
		name     string
		results  []error
		cancelOn int
		tries    int
		want     error
	}{
		{name: "succeeds at once", results: []error{nil}, tries: 1},
		{name: "succeeds on the last try", results: []error{busy, busy, nil}, tries: 3},
		{name: "always busy", results: []error{busy, busy, busy, busy, busy}, tries: 3, want: busy},
		{name: "another error", results: []error{other, nil}, tries: 1, want: other},
		{name: "another error after a busy one", results: []error{busy, other, nil}, tries: 2, want: other},
		{name: "cancelled while busy", results: []error{busy, nil}, cancelOn: 1, tries: 1, want: busy},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			tries := 0
			err := whileBusy(ctx, func() error {
				result := c.results[tries]
				tries++
				if tries == c.cancelOn {
					cancel()
				}
				return result
			})
			if tries != c.tries || !errors.Is(err, c.want) {
				t.Fatalf("%d tries and %v, want %d and %v", tries, err, c.tries, c.want)
			}
		})
	}
}
