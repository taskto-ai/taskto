package nodes

import (
	"testing"

	"taskto.ai/taskto/internal/apitypes/nonnull"
)

func TestNodeListsAreNeverNil(t *testing.T) {
	s, _ := setup(t)
	nodes, err := s.list(t.Context(), 1)
	if err != nil {
		t.Fatal(err)
	}
	nonnull.Require(t, NodeList{Nodes: nodes})
	confirmed(t, s, 1)
	nodes, err = s.list(t.Context(), 1)
	if err != nil || len(nodes) != 1 {
		t.Fatal(nodes, err)
	}
	nonnull.Require(t, NodeList{Nodes: nodes})
}
