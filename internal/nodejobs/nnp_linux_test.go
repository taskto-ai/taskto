package nodejobs

import (
	"testing"
	"time"
)

func TestAJobRunsWithNoNewPrivileges(t *testing.T) {
	e := newEngine(t, t.TempDir())
	req := request(t, "grep NoNewPrivs /proc/self/status", time.Hour)
	if _, err := e.Start(req); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the end", func() bool { return statusOf(t, e, req.ID) == Exited })
	if info, _ := e.Get(req.ID, TailMax); info.Tail != "NoNewPrivs:\t1\n" {
		t.Fatalf("tail %q", info.Tail)
	}
}
