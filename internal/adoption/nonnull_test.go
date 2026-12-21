package adoption

import (
	"testing"

	"taskto.ai/taskto/internal/apitypes/nonnull"
)

func TestAdoptionListsAreNeverNil(t *testing.T) {
	w := newWorld(t)
	all := w.people(20)
	admin := w.admin(all)
	empty, err := w.view(admin, RangeInput{From: str(span), To: str(day)})
	if err != nil {
		t.Fatal(err)
	}
	nonnull.Require(t, empty)
	w.group("Team", ids(0, 10, all))
	filled, err := w.view(admin, RangeInput{From: str(span), To: str(day)})
	if err != nil {
		t.Fatal(err)
	}
	nonnull.Require(t, filled)
	small := newWorld(t)
	suppressed, err := small.view(small.admin(small.people(2)), RangeInput{From: str(span), To: str(day)})
	if err != nil {
		t.Fatal(err)
	}
	nonnull.Require(t, suppressed)
}
