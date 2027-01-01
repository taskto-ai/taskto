package waiting

import (
	"context"
	"errors"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apitypes/nonnull"
)

func reads(kind string, list List, err error) Source {
	return Source{Kind: kind, Read: func(context.Context, int64, int64) (List, error) { return list, err }}
}

func TestWaitingListsAreNeverNil(t *testing.T) {
	for _, s := range []*Service{New(), New(reads("a", List{}, nil))} {
		list, err := s.List(t.Context(), 1, 1)
		if err != nil {
			t.Fatal(err)
		}
		nonnull.Require(t, list)
	}
}

func TestWhatExpiresFirstComesFirstThenTheOldest(t *testing.T) {
	at := func(minute int) *time.Time {
		v := time.Date(2026, 12, 1, 10, minute, 0, 0, time.UTC)
		return &v
	}
	got, err := New(
		reads("a", List{Items: []Item{{ID: "undated"}, {ID: "new", Since: at(9)}, {ID: "expires later", Since: at(1), Until: at(40)}}}, nil),
		reads("b", List{Items: []Item{{ID: "old", Since: at(2)}, {ID: "expires soon", Since: at(8), Until: at(20)}}}, nil),
	).List(t.Context(), 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"expires soon", "expires later", "old", "new", "undated"} {
		if got.Items[i].ID != want {
			t.Fatalf("item %d is %q, want %q", i, got.Items[i].ID, want)
		}
	}
}

func TestASourceThatFailsIsNamedAndHidesNoOther(t *testing.T) {
	got, err := New(reads("a", List{}, errors.New("private detail")), reads("b", List{Items: []Item{{ID: "b:1"}}}, nil)).List(t.Context(), 1, 1)
	if err != nil || len(got.Items) != 1 || len(got.Unread) != 1 || got.Unread[0] != (Unread{Kind: "a"}) {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestASourceThatHangsIsUnreadAfterOneWaitForAll(t *testing.T) {
	hangs := func(kind string) Source {
		return Source{Kind: kind, Read: func(ctx context.Context, _, _ int64) (List, error) {
			<-ctx.Done()
			return List{}, ctx.Err()
		}}
	}
	s := New(hangs("a"), hangs("b"), hangs("c"), reads("d", List{Items: []Item{{ID: "d:1"}}}, nil))
	s.sourceWait = 200 * time.Millisecond
	started := time.Now()
	got, err := s.List(t.Context(), 1, 1)
	if took := time.Since(started); err != nil || len(got.Items) != 1 || len(got.Unread) != 3 || took > 2*s.sourceWait {
		t.Fatalf("got %+v, %v after %s", got, err, took)
	}
}
