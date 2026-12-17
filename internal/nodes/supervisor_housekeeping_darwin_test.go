package nodes

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

type housekeepingFixture struct {
	h       housekeeping
	dir     string
	outputs []*os.File
	errs    chan error
}

func newHousekeepingFixture(t *testing.T) *housekeepingFixture {
	t.Helper()
	dir := t.TempDir()
	f := &housekeepingFixture{dir: dir, errs: make(chan error, 8)}
	for range 2 {
		out, err := os.Open(os.DevNull)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = out.Close() })
		f.outputs = append(f.outputs, out)
	}
	f.h = housekeeping{
		log:     filepath.Join(dir, "node.log"),
		pidFile: filepath.Join(dir, supervisorPIDName),
		owner:   uint32(os.Getuid() & math.MaxInt32),
		outputs: []int{int(f.outputs[0].Fd()), int(f.outputs[1].Fd())},
		report:  func(err error) { f.errs <- err },
	}
	return f
}

func (f *housekeepingFixture) write(t *testing.T, text string) {
	t.Helper()
	for _, out := range f.outputs {
		if _, err := unix.Write(int(out.Fd()), []byte(text)); err != nil {
			t.Fatal(err)
		}
	}
}

func readText(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestTheSupervisorsOutputGoesToItsLogAndItsPidToItsPidFile(t *testing.T) {
	f := newHousekeepingFixture(t)
	stop, err := f.h.start(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	f.write(t, "line\n")
	if got := readText(t, f.h.log); got != "line\nline\n" {
		t.Fatalf("%q", got)
	}
	if got := readText(t, f.h.pidFile); got != strconv.Itoa(os.Getpid())+"\n" {
		t.Fatalf("%q", got)
	}
	info, err := os.Stat(f.h.pidFile)
	if err != nil || info.Mode().Perm() != 0600 {
		t.Fatalf("%v %v", info, err)
	}
	stop()
	if _, err := os.Lstat(f.h.pidFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the pid file was left: %v", err)
	}
}

func TestTheSupervisorWritesToTheNewLogAfterTheOldOneWasRotatedAndItWasToldToReopen(t *testing.T) {
	f := newHousekeepingFixture(t)
	stop, err := f.h.start(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	f.write(t, "before\n")
	if err := os.Rename(f.h.log, f.h.log+".0"); err != nil {
		t.Fatal(err)
	}
	f.write(t, "still the old file\n")
	if err := unix.Kill(os.Getpid(), unix.SIGHUP); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Lstat(f.h.log); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the log was not opened again")
		}
		time.Sleep(10 * time.Millisecond)
	}
	f.write(t, "after\n")
	if got := readText(t, f.h.log); got != "after\nafter\n" {
		t.Fatalf("new log %q", got)
	}
	if got := readText(t, f.h.log+".0"); !strings.HasPrefix(got, "before\n") || strings.Contains(got, "after") {
		t.Fatalf("old log %q", got)
	}
}

func TestAFailedReopenIsReportedAndTheOldLogKeepsReceivingOutput(t *testing.T) {
	f := newHousekeepingFixture(t)
	stop, err := f.h.start(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	other := filepath.Join(f.dir, "other")
	if err := os.WriteFile(other, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(f.h.log); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, f.h.log); err != nil {
		t.Fatal(err)
	}
	if err := unix.Kill(os.Getpid(), unix.SIGHUP); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-f.errs:
		if !errors.Is(err, unix.ELOOP) {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the failed reopen was not reported")
	}
	f.write(t, "kept\n")
}

func TestTheSupervisorRefusesALogOrAPidFileThatIsNotAPlainFileOfTheExpectedOwner(t *testing.T) {
	for name, prepare := range map[string]func(f *housekeepingFixture, t *testing.T){
		"log is a link": func(f *housekeepingFixture, t *testing.T) {
			target := filepath.Join(f.dir, "target")
			if err := os.WriteFile(target, nil, 0600); err != nil {
				t.Fatal(err)
			}
			mustSymlink(t, target, f.h.log)
		},
		"log of another owner":     func(f *housekeepingFixture, _ *testing.T) { f.h.owner++ },
		"log has two links":        func(f *housekeepingFixture, t *testing.T) { linkedFile(t, f.h.log, f.dir) },
		"pid file is a link":       func(f *housekeepingFixture, t *testing.T) { f.mustLog(t); f.linkTo(t, f.h.pidFile) },
		"pid file has two links":   func(f *housekeepingFixture, t *testing.T) { f.mustLog(t); linkedFile(t, f.h.pidFile, f.dir) },
		"log directory is missing": func(f *housekeepingFixture, t *testing.T) { f.h.log = filepath.Join(f.dir, "missing", "x") },
	} {
		f := newHousekeepingFixture(t)
		prepare(f, t)
		if stop, err := f.h.start(context.Background()); err == nil {
			stop()
			t.Errorf("%s: accepted", name)
		}
	}
}

func (f *housekeepingFixture) mustLog(t *testing.T) {
	t.Helper()
	if err := os.WriteFile(f.h.log, nil, 0600); err != nil {
		t.Fatal(err)
	}
}

func mustSymlink(t *testing.T, target, path string) {
	t.Helper()
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}

func linkedFile(t *testing.T, path, dir string) {
	t.Helper()
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(path, filepath.Join(dir, "second-"+filepath.Base(path))); err != nil {
		t.Fatal(err)
	}
}

func (f *housekeepingFixture) linkTo(t *testing.T, path string) {
	t.Helper()
	target := filepath.Join(f.dir, "pid-target")
	if err := os.WriteFile(target, nil, 0600); err != nil {
		t.Fatal(err)
	}
	mustSymlink(t, target, path)
}
