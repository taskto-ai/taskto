package nodejobs

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestAJobStoppedBeforeItStartedNeverStarts(t *testing.T) {
	e := newEngine(t, t.TempDir())
	req := request(t, "echo ran", time.Hour)
	if err := e.Forbid(req.ID); err != nil {
		t.Fatal(err)
	}
	if err := e.Forbid(req.ID); err != nil {
		t.Fatalf("forbidding twice: %v", err)
	}
	if _, err := e.Start(req); !errors.Is(err, ErrStopped) {
		t.Fatalf("a start after its stop: %v", err)
	}
	if _, err := e.Get(req.ID, 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a job that never started: %v", err)
	}
	if _, err := os.Stat(filepath.Join(e.cfg.Root, req.ID, specName)); err == nil {
		t.Fatal("a spec was written for a stopped job")
	}
}

func TestForbiddingAJobThatExistsChangesNothing(t *testing.T) {
	e := newEngine(t, t.TempDir())
	req := request(t, "echo ran", time.Hour)
	if _, err := e.Start(req); err != nil {
		t.Fatal(err)
	}
	if err := e.Forbid(req.ID); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the end", func() bool { return statusOf(t, e, req.ID) == Exited })
	if _, err := os.Stat(filepath.Join(e.cfg.Root, req.ID, tombName)); err == nil {
		t.Fatal("a job that exists got a tombstone")
	}
	if err := e.Forbid("../escape"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("forbidding a bad id: %v", err)
	}
}
