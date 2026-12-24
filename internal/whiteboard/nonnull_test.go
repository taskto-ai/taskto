package whiteboard

import (
	"testing"

	"taskto.ai/taskto/internal/apitypes/nonnull"
)

func TestTheSnapshotsElementsAndViewAreNeverNil(t *testing.T) {
	nonnull.Require(t, (&board{}).snapshot())
}
