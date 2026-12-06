package serversettings

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"
)

func (w *world) holdTheWriteLock() *sql.Tx {
	w.t.Helper()
	tx, err := w.db.BeginTx(context.Background(), nil)
	if err != nil {
		w.t.Fatal(err)
	}
	return tx
}

func (w *world) queue(s *Service, actor int64, changes []Change) chan error {
	w.t.Helper()
	done := make(chan error, 1)
	go func() { done <- s.Update(context.Background(), actor, changes) }()
	deadline := time.Now().Add(5 * time.Second)
	for w.db.Stats().InUse < 2 {
		if time.Now().After(deadline) {
			w.t.Fatal("the write never queued behind the lock")
		}
		time.Sleep(time.Millisecond)
	}
	time.Sleep(300 * time.Millisecond)
	return done
}

func (w *world) result(done chan error) error {
	w.t.Helper()
	select {
	case err := <-done:
		return err
	case <-time.After(10 * time.Second):
		w.t.Fatal("the queued write never finished")
		return nil
	}
}

func TestAWriteQueuedBehindAnotherChecksTheRowsTheOtherCommitted(t *testing.T) {
	w := newWorld(t)
	s := w.service(host(t, nil, nil), "smtp_host", "smtp_from")
	holder := w.holdTheWriteLock()
	done := w.queue(s, w.op, []Change{Clear("smtp_from")})
	if _, err := holder.Exec(`INSERT INTO server_settings (name, value, updated_at) VALUES ('smtp_host', 'smtp.example.org', 'x'), ('smtp_from', 'a@example.org', 'x')`); err != nil {
		t.Fatal(err)
	}
	if err := holder.Commit(); err != nil {
		t.Fatal(err)
	}
	wantKind(t, w.result(done), KindInvalid)
	if n := w.count(`SELECT count(*) FROM server_settings WHERE name = 'smtp_from'`); n != 1 {
		t.Fatalf("the sender the other writer committed was cleared: %d rows", n)
	}
	if w.events() != 0 {
		t.Fatalf("a refused clear recorded %d events", w.events())
	}
}

func TestAWriteQueuedBehindADisableIsRefused(t *testing.T) {
	w := newWorld(t)
	s := w.service(host(t, nil, nil), "push_contact")
	holder := w.holdTheWriteLock()
	done := w.queue(s, w.op, []Change{Set("push_contact", "mailto:ops@example.org")})
	if _, err := holder.Exec(`UPDATE users SET disabled_at = '2026-12-05T00:00:00Z' WHERE id = ?`, w.op); err != nil {
		t.Fatal(err)
	}
	if err := holder.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := w.result(done); !errors.Is(err, ErrNotOperator) {
		t.Fatalf("a write that waited while its operator was disabled: %v", err)
	}
	if w.rows() != 0 || w.events() != 0 {
		t.Fatalf("it left %d rows and %d events", w.rows(), w.events())
	}
}

func TestAWriteQueuedBehindADemotionIsRefused(t *testing.T) {
	w := newWorld(t)
	s := w.service(host(t, nil, nil), "push_contact")
	holder := w.holdTheWriteLock()
	done := w.queue(s, w.op, []Change{Set("push_contact", "mailto:ops@example.org")})
	if _, err := holder.Exec(`UPDATE memberships SET role = 'member' WHERE user_id = ?`, w.op); err != nil {
		t.Fatal(err)
	}
	if err := holder.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := w.result(done); !errors.Is(err, ErrNotOperator) {
		t.Fatalf("a write that waited while its operator was demoted: %v", err)
	}
	if w.rows() != 0 {
		t.Fatalf("it left %d rows", w.rows())
	}
}
