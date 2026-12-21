package backup

import (
	"context"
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
