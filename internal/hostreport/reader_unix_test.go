//go:build unix

package hostreport

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

var me = sync.OnceValue(func() uint32 {
	file, err := os.CreateTemp("", "owner")
	if err != nil {
		panic(err)
	}
	defer func() { _ = os.Remove(file.Name()) }()
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil {
		panic(err)
	}
	return info.Sys().(*syscall.Stat_t).Uid
})

func place(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

func readWithin(t *testing.T, r *Reader, now time.Time) Result {
	t.Helper()
	done := make(chan Result, 1)
	go func() { done <- r.Read(context.Background(), now) }()
	select {
	case got := <-done:
		return got
	case <-time.After(5 * time.Second):
		t.Fatal("the read did not end")
		return Result{}
	}
}

func TestAReportInTheDirectoryIsReadAsCurrent(t *testing.T) {
	got := readWithin(t, New(place(t, full), me()), collected.Add(time.Minute))
	if got.State != StateCurrent || got.Report == nil || got.Report.Archives == nil {
		t.Fatalf("%+v", got)
	}
}

func TestNoReportIsMissingAndNeverAnEmptyOne(t *testing.T) {
	for name, dir := range map[string]string{
		"no file":      t.TempDir(),
		"no directory": filepath.Join(t.TempDir(), "gone"),
		"no setting":   "",
	} {
		got := readWithin(t, New(dir, me()), collected)
		if got.State != StateMissing || got.Report != nil {
			t.Errorf("%s: %+v", name, got)
		}
	}
	var none *Reader
	if got := none.Read(context.Background(), collected); got.State != StateMissing {
		t.Errorf("no reader: %+v", got)
	}
}

func TestAHostileFileIsInvalidAndNeverRead(t *testing.T) {
	secret := filepath.Join(t.TempDir(), "elsewhere.json")
	if err := os.WriteFile(secret, []byte(full), 0o644); err != nil {
		t.Fatal(err)
	}
	cases := map[string]func(t *testing.T, dir string){
		"a link to a valid report": func(t *testing.T, dir string) {
			if err := os.Symlink(secret, filepath.Join(dir, FileName)); err != nil {
				t.Fatal(err)
			}
		},
		"a link to nothing": func(t *testing.T, dir string) {
			if err := os.Symlink(filepath.Join(dir, "none"), filepath.Join(dir, FileName)); err != nil {
				t.Fatal(err)
			}
		},
		"a named pipe": func(t *testing.T, dir string) {
			if err := syscall.Mkfifo(filepath.Join(dir, FileName), 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"a directory": func(t *testing.T, dir string) {
			if err := os.Mkdir(filepath.Join(dir, FileName), 0o755); err != nil {
				t.Fatal(err)
			}
		},
		"a file one byte over the cap": func(t *testing.T, dir string) {
			body := full[:len(full)-1] + strings.Repeat(" ", MaxBytes+1-len(full)+1)
			if len(body) != MaxBytes+1 {
				t.Fatalf("test body is %d bytes", len(body))
			}
			if err := os.WriteFile(filepath.Join(dir, FileName), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"a file far over the cap": func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, FileName), []byte(strings.Repeat("{", 1<<20)), 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"malformed json": func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, FileName), []byte(`{"version":1,`), 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"an empty file": func(t *testing.T, dir string) {
			if err := os.WriteFile(filepath.Join(dir, FileName), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"an unknown field": func(t *testing.T, dir string) {
			body := strings.Replace(full, `"version":1`, `"version":1,"host":"box"`, 1)
			if err := os.WriteFile(filepath.Join(dir, FileName), []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, plant := range cases {
		dir := t.TempDir()
		plant(t, dir)
		got := readWithin(t, New(dir, me()), collected)
		if got.State != StateInvalid || got.Report != nil {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestAFileOfAnotherOwnerIsInvalidEvenWhenItIsPerfect(t *testing.T) {
	dir := place(t, full)
	if got := readWithin(t, New(dir, me()+1), collected); got.State != StateInvalid || got.Report != nil {
		t.Fatalf("%+v", got)
	}
	if got := readWithin(t, New(dir, me()), collected); got.State != StateCurrent {
		t.Fatalf("its owner: %+v", got)
	}
}

func TestADirectoryReachedByALinkIsTheOperatorsOwnChoice(t *testing.T) {
	real := place(t, full)
	linked := filepath.Join(t.TempDir(), "report")
	if err := os.Symlink(real, linked); err != nil {
		t.Fatal(err)
	}
	if got := readWithin(t, New(linked, me()), collected); got.State != StateCurrent {
		t.Fatalf("a directory reached by a link is the operator's own choice: %+v", got)
	}
}

func TestAStaleReportIsStaleAndKeepsItsTime(t *testing.T) {
	got := readWithin(t, New(place(t, full), me()), collected.Add(2*time.Hour))
	if got.State != StateStale || got.Report == nil || !got.Report.Collected.Equal(collected) {
		t.Fatalf("%+v", got)
	}
}

func TestAReportFromTheFutureIsInvalid(t *testing.T) {
	got := readWithin(t, New(place(t, full), me()), collected.Add(-time.Hour))
	if got.State != StateInvalid || got.Report != nil {
		t.Fatalf("%+v", got)
	}
}

func TestAReadThatCannotHappenIsUnavailableAndNotMissing(t *testing.T) {
	file := filepath.Join(t.TempDir(), "afile")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := readWithin(t, New(file, me()), collected); got.State != StateUnavailable || got.Report != nil {
		t.Errorf("a directory that is a file: %+v", got)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := New(place(t, full), me()).Read(ctx, collected); got.State != StateUnavailable || got.Report != nil {
		t.Errorf("a canceled request: %+v", got)
	}
	if os.Getuid() != 0 {
		dir := place(t, full)
		if err := os.Chmod(filepath.Join(dir, FileName), 0); err != nil {
			t.Fatal(err)
		}
		if got := readWithin(t, New(dir, me()), collected); got.State != StateUnavailable || got.Report != nil {
			t.Errorf("a file that cannot be opened: %+v", got)
		}
	}
}

func TestAReplacementIsSeenWholeAsTheOldReportOrTheNewOne(t *testing.T) {
	dir := t.TempDir()
	older := `{"version":1,"collected":"2026-12-10T12:00:00Z","docker_images_bytes":1}` + "\n"
	newer := `{"version":1,"collected":"2026-12-10T12:10:00Z","docker_images_bytes":2,"archives":{"count":9,"bytes":9,"partial_count":0,"partial_bytes":0}}` + "\n"
	target := filepath.Join(dir, FileName)
	if err := os.WriteFile(target, []byte(older), 0o644); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	var writer sync.WaitGroup
	writer.Add(1)
	go func() {
		defer writer.Done()
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			body := older
			if i%2 == 0 {
				body = newer
			}
			temp := filepath.Join(dir, ".report.tmp")
			if err := os.WriteFile(temp, []byte(body), 0o644); err != nil {
				return
			}
			if err := os.Rename(temp, target); err != nil {
				return
			}
		}
	}()
	reader := New(dir, me())
	now := time.Date(2026, 12, 10, 12, 15, 0, 0, time.UTC)
	for range 2000 {
		got := reader.Read(context.Background(), now)
		if got.State != StateCurrent || got.Report == nil || got.Report.DockerImagesBytes == nil {
			close(stop)
			writer.Wait()
			t.Fatalf("a replacement was seen half done or not at all: %+v", got)
		}
		images, archives := *got.Report.DockerImagesBytes, got.Report.Archives
		if (images == 1) != (archives == nil) || (images == 2) != (archives != nil && archives.Count == 9) {
			close(stop)
			writer.Wait()
			t.Fatalf("the old report's and the new one's fields were mixed: %+v", got.Report)
		}
	}
	close(stop)
	writer.Wait()
}

func TestAReplacedReportIsReadAgainEveryTime(t *testing.T) {
	dir := place(t, full)
	reader := New(dir, me())
	now := collected.Add(time.Minute)
	if got := reader.Read(context.Background(), now); got.State != StateCurrent {
		t.Fatalf("%+v", got)
	}
	if err := os.WriteFile(filepath.Join(dir, FileName), []byte(`{"version":1,`), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := reader.Read(context.Background(), now); got.State != StateInvalid || got.Report != nil {
		t.Fatalf("the earlier good report was used after the file broke: %+v", got)
	}
	if err := os.Remove(filepath.Join(dir, FileName)); err != nil {
		t.Fatal(err)
	}
	if got := reader.Read(context.Background(), now); got.State != StateMissing || got.Report != nil {
		t.Fatalf("the earlier good report was used after the file went: %+v", got)
	}
}

func TestAPipeHoldingAPerfectReportIsStillNotARegularFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	if err := syscall.Mkfifo(path, 0o644); err != nil {
		t.Fatal(err)
	}
	holder, err := unix.Open(path, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = unix.Close(holder) }()
	writer, err := unix.Open(path, unix.O_WRONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := unix.Write(writer, []byte(full)); err != nil {
		t.Fatal(err)
	}
	if err := unix.Close(writer); err != nil {
		t.Fatal(err)
	}
	got := readWithin(t, New(dir, me()), collected.Add(time.Minute))
	if got.State != StateInvalid || got.Report != nil {
		t.Fatalf("a report was read from a pipe: %+v", got)
	}
}

func TestASocketAtTheReportsNameIsInvalidOnEverySystem(t *testing.T) {
	dir, err := os.MkdirTemp("", "hr")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	listener, err := net.Listen("unix", filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	got := readWithin(t, New(dir, me()), collected)
	if got.State != StateInvalid || got.Report != nil {
		t.Fatalf("a socket at the report's name: %+v", got)
	}
}

func TestADirectoryThatCannotBeReachedIsUnavailableAndNeverAnInvalidReport(t *testing.T) {
	root := t.TempDir()
	loop := filepath.Join(root, "loop")
	if err := os.Symlink(loop, loop); err != nil {
		t.Fatal(err)
	}
	through := filepath.Join(root, "through")
	if err := os.Symlink(filepath.Join(through, "inner"), through); err != nil {
		t.Fatal(err)
	}
	notADirectory := filepath.Join(root, "file")
	if err := os.WriteFile(notADirectory, []byte(full), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, dir := range map[string]string{
		"a link to itself":           loop,
		"a link loop in the path":    filepath.Join(through, "inner"),
		"a file where a folder goes": notADirectory,
		"a path below a plain file":  filepath.Join(notADirectory, "below"),
	} {
		got := readWithin(t, New(dir, me()), collected)
		if got.State != StateUnavailable || got.Report != nil {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestEveryDescriptorTheReaderOpensIsClosedOnExec(t *testing.T) {
	dir := place(t, full)
	dirFD, err := openDirectory(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = unix.Close(dirFD) }()
	entryFD, err := openEntry(dirFD, FileName)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = unix.Close(entryFD) }()
	for name, fd := range map[string]int{"the directory": dirFD, "the report": entryFD} {
		flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0)
		if err != nil {
			t.Fatal(err)
		}
		if flags&unix.FD_CLOEXEC == 0 {
			t.Errorf("%s is inherited by a child process", name)
		}
	}
}

func TestAFileAlreadyOverTheCapIsRefusedBeforeAnyOfItIsRead(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	if err := os.WriteFile(path, []byte(strings.Repeat(" ", MaxBytes+1)), 0o644); err != nil {
		t.Fatal(err)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = file.Close() }()
	if err := inspect(int(file.Fd()), me()); !errors.Is(err, errTooLarge) {
		t.Fatalf("a file over the cap: %v", err)
	}
	if err := os.WriteFile(path, []byte(strings.Repeat(" ", MaxBytes)), 0o644); err != nil {
		t.Fatal(err)
	}
	exact, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = exact.Close() }()
	if err := inspect(int(exact.Fd()), me()); err != nil {
		t.Fatalf("a file at the cap: %v", err)
	}
}
