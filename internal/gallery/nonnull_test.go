package gallery

import (
	"testing"

	"taskto.ai/taskto/internal/apitypes/nonnull"
)

func TestGalleryListsAreNeverNil(t *testing.T) {
	f := newFixture(t)
	nonnull.Require(t, f.listing(false))

	f.publish(1, "crm")
	f.mustRefresh()
	got := f.listing(false)
	if len(got.Apps) != 1 {
		t.Fatalf("listing = %+v", got)
	}
	nonnull.Require(t, got)
}
