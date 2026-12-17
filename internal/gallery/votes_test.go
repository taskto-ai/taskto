package gallery

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestPopularityRefusesAUserWhoIsNoLongerAMember(t *testing.T) {
	f := newFixture(t)
	f.publish(1, "crm")
	f.mustRefresh()
	out := f.listing(false)
	if err := f.svc.popularity(context.Background(), 1, 424242, &out); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("popularity for a non-member = %v, want sql.ErrNoRows", err)
	}
	for _, a := range out.Apps {
		if a.Votes != 0 || a.Voted || a.VoteRevision != "" {
			t.Fatalf("a refused read still filled %+v", a)
		}
	}
}
