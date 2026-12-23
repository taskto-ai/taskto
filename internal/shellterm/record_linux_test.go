package shellterm

import (
	"path/filepath"
	"testing"
)

func TestARealScopeLetsTheStartSweepEndADetachedProgram(t *testing.T) {
	scope := userScope(t)
	dir := realDir(t)
	records := filepath.Join(dir, "records")
	node := startNode(t, dir, scope)
	detached := pidIn(t, filepath.Join(dir, "detached"))
	killNodeAndHelper(t, node, records)
	if !alive(detached) {
		t.Fatal("the detached program ended before the sweep: this test proves nothing")
	}
	if err := Sweep(records); err != nil {
		t.Fatal(err)
	}
	if alive(detached) {
		t.Fatal("a detached program of the killed node's terminal is still running")
	}
}
