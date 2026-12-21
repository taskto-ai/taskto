package backup

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"
)

func TestTheStatusNamesTheDamagedRepositoriesOfTheBackupThatJustRan(t *testing.T) {
	s, clock, runner := newTestScheduler(t, at("2026-01-02T03:15:00Z"))
	damaged := []string{"workspaces/1/spaces/2/.git"}
	runner.onBackup = func() {
		if err := WriteWarnings(s.DataDir, Warnings{Created: clock.now().Add(time.Second), Damaged: damaged}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Attempt(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := readStatus(t, s.DataDir).DamagedRepositories; !slices.Equal(got, damaged) {
		t.Fatalf("damaged = %v, want %v", got, damaged)
	}

	runner.onBackup = nil
	clock.t = clock.t.Add(24 * time.Hour)
	if _, err := s.Attempt(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := readStatus(t, s.DataDir).DamagedRepositories; len(got) != 0 {
		t.Fatalf("damaged = %v, want the warnings of an older backup left out", got)
	}
}

func TestTheStatusDropsTheDamagedRepositoriesOnceABackupFindsNone(t *testing.T) {
	s, clock, runner := newTestScheduler(t, at("2026-01-02T03:15:00Z"))
	runner.onBackup = func() {
		if err := WriteWarnings(s.DataDir, Warnings{Created: clock.now().Add(time.Second), Damaged: []string{"workspaces/1/spaces/2/.git"}}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Attempt(context.Background()); err != nil {
		t.Fatal(err)
	}
	clock.t = clock.t.Add(24 * time.Hour)
	runner.onBackup = func() {
		if err := WriteWarnings(s.DataDir, Warnings{Created: clock.now().Add(time.Second)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.Attempt(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := readStatus(t, s.DataDir).DamagedRepositories; len(got) != 0 {
		t.Fatalf("damaged = %v, want none", got)
	}
}

func TestReadWarningsKeepsOnlyRepositoryNamesAndCapsTheirNumber(t *testing.T) {
	dir := t.TempDir()
	damaged := []string{"server.key", "../../etc/passwd", "workspaces/1/spaces/2/.git", "workspaces/x/spaces/2/.git", "workspaces/1/spaces/2/.git/objects", "a\nforged line"}
	for i := range 1500 {
		damaged = append(damaged, fmt.Sprintf("workspaces/1/spaces/%d/.git", i+10))
	}
	if err := WriteWarnings(dir, Warnings{Created: time.Now(), Damaged: damaged}); err != nil {
		t.Fatal(err)
	}
	w, ok := readWarnings(dir)
	if !ok {
		t.Fatal("the warnings weren't read")
	}
	if len(w.Damaged) != maxWarnings {
		t.Fatalf("kept %d names, want %d", len(w.Damaged), maxWarnings)
	}
	if w.Damaged[0] != "workspaces/1/spaces/2/.git" || w.Damaged[1] != "workspaces/1/spaces/10/.git" {
		t.Fatalf("kept %v, want the repository names only, in order", w.Damaged[:2])
	}
	for _, name := range w.Damaged {
		if !spaceGit.MatchString(name) {
			t.Fatalf("kept %q", name)
		}
	}
}
