package nodes

import (
	"testing"

	"taskto.ai/taskto/internal/apitypes/nonnull"
)

func TestNodeListsAreNeverNil(t *testing.T) {
	s, _ := setup(t)
	list, err := s.list(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	nonnull.Require(t, list)
	confirmed(t, s, 1)
	list, err = s.list(t.Context(), 1)
	if err != nil || len(list.Nodes) != 1 {
		t.Fatal(list, err)
	}
	nonnull.Require(t, list)
}

func TestNodeFolderListsAreNeverNil(t *testing.T) {
	s, _ := setup(t)
	n := confirmed(t, s, 1, 1)
	list, err := s.Folders(t.Context(), 1, n.ID)
	if err != nil {
		t.Fatal(err)
	}
	nonnull.Require(t, list)
}
