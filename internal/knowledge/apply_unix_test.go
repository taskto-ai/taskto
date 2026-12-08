//go:build unix

package knowledge

import (
	"fmt"
	"syscall"
	"testing"
)

func TestApplyStagesManyFilesWithoutHoldingOneOpenFileForEach(t *testing.T) {
	var before syscall.Rlimit
	if err := syscall.Getrlimit(syscall.RLIMIT_NOFILE, &before); err != nil {
		t.Skip(err)
	}
	const limit, puts = 200, 400
	if before.Cur <= limit {
		t.Skip("the open file limit is already low")
	}
	lowered := before
	lowered.Cur = limit
	if err := syscall.Setrlimit(syscall.RLIMIT_NOFILE, &lowered); err != nil {
		t.Skip(err)
	}
	t.Cleanup(func() { _ = syscall.Setrlimit(syscall.RLIMIT_NOFILE, &before) })
	s, _ := newStore(t, Options{})
	sp := writable(1)
	ops := make([]Op, puts)
	for i := range ops {
		ops[i] = putOp(fmt.Sprintf("notes/%d.md", i), "", fmt.Sprintf("note %d", i))
	}

	res, err := s.Apply(ctx, sp, ops, cli, "")

	if err != nil {
		t.Fatal(err)
	}
	if res.Commit == "" || len(res.Files) != puts {
		t.Fatalf("commit %q with %d results", res.Commit, len(res.Files))
	}
	for _, f := range res.Files {
		if f.Outcome != OutcomeSaved {
			t.Fatalf("%s: %q (%q)", f.Path, f.Outcome, f.Code)
		}
	}
}
