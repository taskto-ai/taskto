package nodejobs

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestAJobStoppedBeforeItStartedNeverStarts(t *testing.T) {
	e := newEngine(t, t.TempDir())
	req := request(t, "echo ran", time.Hour)
	for range 2 {
		if _, err := e.StopFor(req.ID, req.User); !errors.Is(err, ErrStopped) {
			t.Fatalf("stopping a job that never started: %v", err)
		}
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

func TestAStopThatRacesAStartStopsTheJobTheStartMade(t *testing.T) {
	root := t.TempDir()
	e := newEngine(t, root)
	e.cfg.StopWait = 2 * time.Minute
	req := request(t, "sleep 60", time.Hour)
	inside := make(chan struct{})
	release := make(chan struct{})
	stopping := make(chan struct{})
	e.pause = func(name string) {
		switch name {
		case "start":
			close(inside)
			<-release
		case "stop":
			close(stopping)
		}
	}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		if _, err := e.Start(req); err != nil {
			t.Error(err)
		}
	}()
	<-inside
	stopped := make(chan error, 1)
	go func() {
		info, err := e.StopFor(req.ID, req.User)
		if err == nil && info.Status != Stopped {
			err = errors.New("the stop answered " + string(info.Status))
		}
		stopped <- err
	}()
	<-stopping
	close(release)
	wg.Wait()
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatalf("the stop that raced the start: %v", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the stop never answered")
	}
	if statusOf(t, e, req.ID) != Stopped {
		t.Fatal("the job the start made is still running")
	}
}

func TestStoppingAnotherPersonsJobOrABadIDChangesNothing(t *testing.T) {
	e := newEngine(t, t.TempDir())
	gate := filepath.Join(t.TempDir(), "gate")
	req := request(t, "while [ ! -e "+gate+" ]; do sleep 0.05; done", time.Hour)
	if _, err := e.Start(req); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.WriteFile(gate, nil, 0o600)
		_, _ = e.Stop(req.ID)
	})
	if _, err := e.StopFor(req.ID, req.User+1); !errors.Is(err, ErrNotFound) {
		t.Fatalf("another person's stop: %v", err)
	}
	if statusOf(t, e, req.ID) != Running {
		t.Fatal("another person stopped the job")
	}
	if _, err := e.StopFor("../escape", req.User); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a bad id: %v", err)
	}
}

func TestAJobFolderIsNeverOutsideTheJobsFolderEvenForAStop(t *testing.T) {
	root := t.TempDir()
	e := newEngine(t, root)
	if _, err := e.StopFor("j../../x", 1); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(filepath.Dir(root))
	for _, entry := range entries {
		if entry.Name() == "x" {
			t.Fatal("a stop wrote outside the jobs folder")
		}
	}
}
