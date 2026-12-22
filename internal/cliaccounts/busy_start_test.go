//go:build unix

package cliaccounts

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/db"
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
