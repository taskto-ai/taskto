package knowledge

import (
	"bytes"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestPutFileGuardedChecksAllStorageKindsAfterReading(t *testing.T) {
	for _, tc := range []struct {
		name      string
		data      []byte
		versioned bool
	}{
		{"note.md", []byte("hello"), true},
		{"small.bin", []byte("small"), true},
		{"large.bin", bytesOf(200, 'x'), false},
		{"video.mp4", []byte("video"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, dir := newStore(t, Options{LargeFileSize: 100})
			sp := writable(1)
			stop := errors.New("revoked")
			reader := bytes.NewReader(tc.data)
			_, err := s.putFileGuarded(ctx, sp, tc.name, reader, "", alice, "", func() (func(), error) {
				if reader.Len() != 0 {
					t.Fatal("guard ran before staging")
				}
				return nil, stop
			})
			if !errors.Is(err, stop) {
				t.Fatalf("guard error = %v", err)
			}
			if _, err := openBytes(t, s, sp, tc.name, ""); !errors.Is(err, ErrNotFound) {
				t.Fatalf("refused file: %v", err)
			}
			if got := objectsOnDisk(t, dir, sp); len(got) != 0 {
				t.Fatalf("refused objects = %v", got)
			}
			allow := func() (func(), error) { return nil, nil }
			res := must[Result](t)(s.putFileGuarded(ctx, sp, tc.name, bytes.NewReader(tc.data), "", alice, "", allow))
			if res.Doc.Versioned != tc.versioned {
				t.Fatalf("versioned = %v", res.Doc.Versioned)
			}
			if got := must[[]byte](t)(openBytes(t, s, sp, tc.name, "")); !bytes.Equal(got, tc.data) {
				t.Fatalf("bytes = %q", got)
			}
			_, err = s.putFileGuarded(ctx, sp, tc.name, bytes.NewReader([]byte("other")), "", alice, "", allow)
			if !errors.Is(err, ErrConflict) {
				t.Fatalf("collision = %v", err)
			}
			if got := must[[]byte](t)(openBytes(t, s, sp, tc.name, "")); !bytes.Equal(got, tc.data) {
				t.Fatal("collision changed file")
			}
		})
	}
}

func TestPutIfRunsItsGuardUnderTheWriteLockAndStopsTheCommit(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	stop := errors.New("revoked")

	if _, err := s.PutIf(ctx, sp, "a.md", []byte("x"), "", alice, "make a", func() error { return stop }); !errors.Is(err, stop) {
		t.Fatalf("err = %v, want the guard's", err)
	}
	if _, err := s.Read(ctx, sp, "a.md", ""); err == nil {
		t.Fatal("a refused change was committed")
	}

	inGuard := make(chan struct{})
	var wrote sync.WaitGroup
	wrote.Add(1)
	go func() {
		defer wrote.Done()
		<-inGuard
		_, _ = s.Put(ctx, sp, "b.md", []byte("y"), "", bob, "make b")
	}()
	if _, err := s.PutIf(ctx, sp, "a.md", []byte("x"), "", alice, "make a", func() error {
		close(inGuard)
		time.Sleep(100 * time.Millisecond)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	wrote.Wait()
	h := must[History](t)(s.History(ctx, sp, "", "", 10))
	if len(h.Commits) != 2 || h.Commits[0].Message != "make b" || h.Commits[1].Message != "make a" {
		t.Fatalf("history = %+v: the other writer didn't wait for the guard's change", h.Commits)
	}
}

func TestFindCommitFindsAChangeByItsMessageWhateverBecameOfTheDocument(t *testing.T) {
	s, _ := newStore(t, Options{})
	sp := writable(1)
	agent := Author{Name: "Alice", Email: "alice@example.com", Agent: "taskto app"}
	made := must[Result](t)(s.Put(ctx, sp, "a.md", []byte("x"), "", agent, "Created by an app [effect 1/2]"))
	must[Result](t)(s.Put(ctx, sp, "a.md", []byte("edited"), made.Doc.Version, alice, "edit"))
	must[Result](t)(s.Move(ctx, sp, "a.md", "moved/a.md", "", alice, "move"))

	c, ok, err := s.FindCommit(ctx, sp, "Created by an app [effect 1/2]", "taskto app")
	if err != nil || !ok || c.Message != "Created by an app [effect 1/2]" {
		t.Fatalf("found = %+v, %v, %v", c, ok, err)
	}
	if _, ok, _ := s.FindCommit(ctx, sp, "Created by an app [effect 1/3]", "taskto app"); ok {
		t.Fatal("found another entry's commit")
	}
	must[Result](t)(s.Put(ctx, sp, "c.md", []byte("z"), "", alice, "Created by an app [effect 1/9]"))
	if _, ok, _ := s.FindCommit(ctx, sp, "Created by an app [effect 1/9]", "taskto app"); ok {
		t.Fatal("found a commit a person made")
	}
	if _, ok, err := s.FindCommit(ctx, writable(2), "x", ""); ok || err != nil {
		t.Fatalf("empty space: %v, %v", ok, err)
	}
}
