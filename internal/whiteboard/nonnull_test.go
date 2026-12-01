package whiteboard

import (
	"testing"

	"taskto.ai/taskto/internal/apitypes/nonnull"
	"taskto.ai/taskto/internal/whiteboard/shapes"
)

func TestTheSnapshotShapesAreNeverNil(t *testing.T) {
	board, err := shapes.Parse([]byte(`{"version":1,"shapes":[]}`))
	if err != nil {
		t.Fatal(err)
	}
	nonnull.Require(t, Snapshot{Board: board})
}
