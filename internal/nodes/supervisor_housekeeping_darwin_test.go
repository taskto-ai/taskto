package nodes

import (
	"context"
	"errors"
	"math"
	"os"
	"path/filepath"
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
		log:      filepath.Join(dir, "node.log"),
		owner:    uint32(os.Getuid() & math.MaxInt32),
		outputs:  []int{int(f.outputs[0].Fd()), int(f.outputs[1].Fd())},
		interval: 10 * time.Millisecond,
		report: func(err error) {
			select {
			case f.errs <- err:
			default:
			}
		},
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

func (f *housekeepingFixture) writeDuringARotation(t *testing.T, text string, deadline time.Time) {
	t.Helper()
	for _, out := range f.outputs {
		_, err := unix.Write(int(out.Fd()), []byte(text))
		for errors.Is(err, unix.EBADF) && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
			_, err = unix.Write(int(out.Fd()), []byte(text))
		}
		if err != nil {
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

func TestTheSupervisorsOutputGoesToItsLog(t *testing.T) {
	f := newHousekeepingFixture(t)
	stop, err := f.h.start(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	f.write(t, "line\n")
	if got := readText(t, f.h.log); got != "line\nline\n" {
		t.Fatalf("%q", got)
	}
}

func TestTheSupervisorWritesToTheNewLogAfterTheOldOneWasRotatedWithNoSignal(t *testing.T) {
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
	deadline := time.Now().Add(10 * time.Second)
	for {
		f.writeDuringARotation(t, "after\n", deadline)
		if data, err := os.ReadFile(f.h.log); err == nil && strings.Contains(string(data), "after") {
			if strings.Contains(string(data), "before") {
				t.Fatalf("the new log holds what was written before the rotation: %q", data)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the supervisor kept writing to the rotated log")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got := readText(t, f.h.log+".0"); !strings.HasPrefix(got, "before\n") {
		t.Fatalf("old log %q", got)
	}
}

func TestARotationThatLeavesNoLogYetMakesTheLogAgain(t *testing.T) {
	f := newHousekeepingFixture(t)
	stop, err := f.h.start(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if err := os.Remove(f.h.log); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		if info, err := os.Lstat(f.h.log); err == nil {
			if info.Mode().Perm() != logFileMode {
				t.Fatalf("mode %o", info.Mode().Perm())
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the log was not made again")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestAFailedReopenIsReportedOnceAndTheOldLogKeepsReceivingOutput(t *testing.T) {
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
	select {
	case err := <-f.errs:
		if !errors.Is(err, unix.ELOOP) {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the failed reopen was not reported")
	}
	time.Sleep(10 * f.h.interval)
	select {
	case err := <-f.errs:
		t.Fatalf("the same failure was reported again: %v", err)
	default:
	}
	f.write(t, "kept\n")
}

func TestTheSupervisorRefusesALogThatIsNotAPlainFileOfTheExpectedOwner(t *testing.T) {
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

func TestALogThatIsAFifoIsRefusedAtOnceWhetherOrNotAnyoneReadsIt(t *testing.T) {
	for _, reader := range []bool{false, true} {
		f := newHousekeepingFixture(t)
		if err := unix.Mkfifo(f.h.log, 0600); err != nil {
			t.Fatal(err)
		}
		if reader {
			fd, err := unix.Open(f.h.log, unix.O_RDONLY|unix.O_NONBLOCK, 0)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = unix.Close(fd) })
		}
		refused := make(chan error, 1)
		go func() {
			stop, err := f.h.start(context.Background())
			if err == nil {
				stop()
			}
			refused <- err
		}()
		select {
		case err := <-refused:
			if err == nil {
				t.Errorf("reader %v: a FIFO was accepted as the log", reader)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("reader %v: opening the log blocked on a FIFO", reader)
		}
	}
}

func TestTheLogStaysBlockingAfterItIsOpenedNonBlocking(t *testing.T) {
	f := newHousekeepingFixture(t)
	fd, err := openOwnedFile(f.h.log, f.h.owner, unix.O_WRONLY|unix.O_APPEND|unix.O_CREAT, logFileMode)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = unix.Close(fd) }()
	if flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0); err != nil || flags&unix.O_NONBLOCK != 0 {
		t.Fatalf("flags %x %v", flags, err)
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
