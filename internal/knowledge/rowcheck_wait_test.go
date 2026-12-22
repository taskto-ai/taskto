package knowledge

import (
	"context"
	"errors"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
)

func TestACancelledRequestStopsWaitingForTheCheckOfItsSpace(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	must[Result](t)(s.Put(ctx, sp, "a.md", []byte("one"), "", alice, ""))
	s.SetSpaceCheck(func(ctx context.Context, _ access.Space) (bool, error) {
		select {
		case <-ctx.Done():
			return false, ctx.Err()
		case <-time.After(10 * time.Second):
			return false, errors.New("the check went on after its request had ended")
		}
	})
	for name, call := range map[string]func(ctx context.Context) error{
		"a read": func(ctx context.Context) error {
			_, err := s.Read(ctx, sp, "a.md", "")
			return err
		},
		"a write": func(ctx context.Context) error {
			_, err := s.Put(ctx, sp, "b.md", []byte("two"), "", alice, "")
			return err
		},
		"a large file": func(ctx context.Context) error {
			_, err := s.Put(ctx, sp, "b.zip", []byte("PK"), "", alice, "")
			return err
		},
		"a save of several files": func(ctx context.Context) error {
			_, err := s.Apply(ctx, sp, []Op{putOp("c.md", "", "three")}, cli, "")
			return err
		},
		"a hold": func(ctx context.Context) error {
			release, err := s.HoldSpace(ctx, sp)
			if err == nil {
				release()
			}
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			request, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
			defer cancel()
			if err := call(request); !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("= %v, want the request's own end", err)
			}
		})
	}
}

func TestTheCheckOfASpaceHasAnEndWhereNoRequestGivesOne(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	sp.Generation = 1
	must[Result](t)(s.Put(ctx, sp, "a.md", []byte("one"), "", alice, ""))
	refused := errors.New("refused by the test")
	var asked int
	s.SetSpaceCheck(func(ctx context.Context, _ access.Space) (bool, error) {
		asked++
		if end, ok := ctx.Deadline(); !ok || time.Until(end) > rowCheckLimit {
			t.Errorf("the check has no end within %v", rowCheckLimit)
		}
		return false, refused
	})
	for name, call := range map[string]func(access.Space) error{"removing": s.RemoveSpace, "setting aside": s.StashSpace} {
		if err := call(sp); !errors.Is(err, refused) {
			t.Fatalf("%s a space whose check fails = %v", name, err)
		}
	}
	if asked != 2 {
		t.Fatalf("asked %d times, want 2", asked)
	}
}
