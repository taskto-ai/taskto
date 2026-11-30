package schedule

import (
	"context"
	"errors"
	"testing"
)

func TestACheckpointIsKeptByTheClaimThatWroteItAndByNoOther(t *testing.T) {
	w := newWorld(t)
	h := w.register(remind)
	h.answer = func(n int, j Job) error {
		ctx := context.Background()
		switch n {
		case 1:
			return w.s.Checkpoint(ctx, w.db, j, []byte(`{"after":7}`))
		case 2:
			if _, err := w.db.Exec(`UPDATE scheduled_jobs SET lease = lease + 1 WHERE id = ?`, j.ID); err != nil {
				return err
			}
			return w.s.Checkpoint(ctx, w.db, j, []byte(`{"after":9}`))
		}
		return nil
	}
	w.schedule(w.job("a", 0))
	w.run()
	if got := string(w.find(w.alice, "a").Payload); got != `{"after":7}` {
		t.Fatalf("payload = %s, want the checkpoint of the claim that holds the job", got)
	}
	if _, err := w.s.Reschedule(context.Background(), w.db, w.job("a", 0)); err != nil {
		t.Fatal(err)
	}
	w.run()
	if got := string(w.find(w.alice, "a").Payload); got == `{"after":9}` {
		t.Fatalf("payload = %s, a claim that was taken over wrote its checkpoint", got)
	}
}

func TestACheckpointIsAJSONObjectWithinThePayloadBound(t *testing.T) {
	w := newWorld(t)
	h := w.register(remind)
	var errs []error
	h.answer = func(_ int, j Job) error {
		ctx := context.Background()
		big := make([]byte, MaxPayload+1)
		for _, p := range [][]byte{[]byte(`[1]`), []byte(`null`), []byte(`{`), big} {
			errs = append(errs, w.s.Checkpoint(ctx, w.db, j, p))
		}
		return nil
	}
	w.schedule(w.job("a", 0))
	w.run()
	if len(errs) != 4 {
		t.Fatalf("%d checkpoints tried, want 4", len(errs))
	}
	for i, err := range errs {
		if !errors.Is(err, ErrInvalid) {
			t.Fatalf("checkpoint %d: %v, want ErrInvalid", i, err)
		}
	}
}
