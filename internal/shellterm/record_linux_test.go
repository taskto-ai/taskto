package shellterm

import (
	"path/filepath"
	"testing"
)

func TestARecordOfAnotherBootEndsNothing(t *testing.T) {
	t.Parallel()
	pid, start := bystander(t)
	records := filepath.Join(realDir(t), "records")
	writeRecord(t, records, record{Boot: "another", Shell: pid, ShellStart: start})
	if err := Sweep(records); err != nil {
		t.Fatal(err)
	}
	if !alive(pid) {
		t.Fatal("a record from before a restart ended a process")
	}
	if left := recordsIn(t, records); len(left) != 0 {
		t.Fatalf("%d old records are left", len(left))
	}
}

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
