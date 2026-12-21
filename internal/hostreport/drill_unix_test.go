//go:build unix

package hostreport

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func placeDrill(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, DrillFileName), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func readDrill(t *testing.T, r *DrillReader, now time.Time) DrillOutcome {
	t.Helper()
	done := make(chan DrillOutcome, 1)
	go func() { done <- r.ReadDrill(context.Background(), now) }()
	select {
	case got := <-done:
		return got
	case <-time.After(5 * time.Second):
		t.Fatal("the read did not end")
		return DrillOutcome{}
	}
}

func TestADrillInTheDirectoryIsReadAsCurrent(t *testing.T) {
	got := readDrill(t, NewDrillReader(placeDrill(t, drillPassed), me()), drillCollected.Add(time.Hour))
	if got.State != StateCurrent || got.Drill == nil || got.Drill.Result != DrillPassed {
		t.Fatalf("%+v", got)
	}
}

func TestNoDrillIsMissingAndNeverAnEmptyOne(t *testing.T) {
	for name, dir := range map[string]string{
		"no file":      t.TempDir(),
		"no directory": filepath.Join(t.TempDir(), "gone"),
		"no setting":   "",
	} {
		got := readDrill(t, NewDrillReader(dir, me()), drillCollected)
		if got.State != StateMissing || got.Drill != nil {
			t.Errorf("%s: %+v", name, got)
		}
	}
	var none *DrillReader
	if got := none.ReadDrill(context.Background(), drillCollected); got.State != StateMissing || got.Drill != nil {
		t.Errorf("no reader: %+v", got)
	}
}

func TestTheDrillReaderOpensItsOwnFileAndNeverTheCollectorsReport(t *testing.T) {
	dir := place(t, full)
	if got := readDrill(t, NewDrillReader(dir, me()), collected); got.State != StateMissing || got.Drill != nil {
		t.Fatalf("a capacity report was read as a drill: %+v", got)
	}
}

func TestAHostileDrillFileIsInvalidAndNeverRead(t *testing.T) {
	elsewhere := filepath.Join(t.TempDir(), "elsewhere.json")
	if err := os.WriteFile(elsewhere, []byte(drillPassed), 0o644); err != nil {
		t.Fatal(err)
	}
	cases := map[string]func(dir string) error{
		"a link to a valid drill": func(dir string) error { return os.Symlink(elsewhere, filepath.Join(dir, DrillFileName)) },
		"a named pipe":            func(dir string) error { return syscall.Mkfifo(filepath.Join(dir, DrillFileName), 0o644) },
		"a directory":             func(dir string) error { return os.Mkdir(filepath.Join(dir, DrillFileName), 0o755) },
		"a file over the cap": func(dir string) error {
			return os.WriteFile(filepath.Join(dir, DrillFileName), []byte(strings.Repeat(" ", MaxBytes+1)), 0o644)
		},
		"malformed json": func(dir string) error {
			return os.WriteFile(filepath.Join(dir, DrillFileName), []byte(`{"version":1,`), 0o644)
		},
		"an unknown field": func(dir string) error {
			body := strings.Replace(drillPassed, `"version":1`, `"version":1,"host":"box"`, 1)
			return os.WriteFile(filepath.Join(dir, DrillFileName), []byte(body), 0o644)
		},
	}
	for name, plant := range cases {
		dir := t.TempDir()
		if err := plant(dir); err != nil {
			t.Fatal(err)
		}
		got := readDrill(t, NewDrillReader(dir, me()), drillCollected)
		if got.State != StateInvalid || got.Drill != nil {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestADrillOfAnotherOwnerIsInvalidEvenWhenItIsPerfect(t *testing.T) {
	dir := placeDrill(t, drillPassed)
	if got := readDrill(t, NewDrillReader(dir, me()+1), drillCollected); got.State != StateInvalid || got.Drill != nil {
		t.Fatalf("%+v", got)
	}
	if got := readDrill(t, NewDrillReader(dir, me()), drillCollected); got.State != StateCurrent {
		t.Fatalf("its owner: %+v", got)
	}
}

func TestAnOldDrillIsStaleAndKeepsItsTimeAndAFutureOneIsInvalid(t *testing.T) {
	r := NewDrillReader(placeDrill(t, drillPassed), me())
	got := readDrill(t, r, drillCollected.Add(DrillStaleAfter+time.Hour))
	if got.State != StateStale || got.Drill == nil || !got.Drill.Collected.Equal(drillCollected) {
		t.Fatalf("%+v", got)
	}
	if got := readDrill(t, r, drillCollected.Add(-time.Hour)); got.State != StateInvalid || got.Drill != nil {
		t.Fatalf("%+v", got)
	}
}

func TestADrillThatCannotBeReadIsUnavailableAndNotMissing(t *testing.T) {
	file := filepath.Join(t.TempDir(), "afile")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := readDrill(t, NewDrillReader(file, me()), drillCollected); got.State != StateUnavailable || got.Drill != nil {
		t.Errorf("a directory that is a file: %+v", got)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := NewDrillReader(placeDrill(t, drillPassed), me()).ReadDrill(ctx, drillCollected); got.State != StateUnavailable || got.Drill != nil {
		t.Errorf("a canceled request: %+v", got)
	}
}

func TestAReplacedDrillIsReadAgainEveryTime(t *testing.T) {
	dir := placeDrill(t, drillPassed)
	r := NewDrillReader(dir, me())
	now := drillCollected.Add(time.Hour)
	if got := readDrill(t, r, now); got.State != StateCurrent {
		t.Fatalf("%+v", got)
	}
	if err := os.WriteFile(filepath.Join(dir, DrillFileName), []byte(`{"version":1,`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := readDrill(t, r, now); got.State != StateInvalid || got.Drill != nil {
		t.Fatalf("the earlier good drill was used after the file broke: %+v", got)
	}
	if err := os.Remove(filepath.Join(dir, DrillFileName)); err != nil {
		t.Fatal(err)
	}
	if got := readDrill(t, r, now); got.State != StateMissing || got.Drill != nil {
		t.Fatalf("the earlier good drill was used after the file went: %+v", got)
	}
}
