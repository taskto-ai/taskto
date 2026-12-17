package nodes

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func openLockTestDirectory(t *testing.T) (int, string, uint32) {
	t.Helper()
	dir := t.TempDir()
	fd, err := unix.Open(dir, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Close(fd) })
	var st unix.Stat_t
	if err = unix.Fstat(fd, &st); err != nil {
		t.Fatal(err)
	}
	return fd, dir, st.Uid
}

func backgroundSleep(ctx context.Context) *exec.Cmd {
	return exec.CommandContext(ctx, "/bin/sh", "-c", "sleep 60 >/dev/null 2>&1 & echo $!")
}

func startOutlivingChild(t *testing.T, lock *stateLock) int {
	t.Helper()
	out, err := runCommand(lock.file, backgroundSleep)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(out)))
	if err != nil {
		t.Fatalf("%q: %v", out, err)
	}
	t.Cleanup(func() { _ = unix.Kill(pid, unix.SIGKILL) })
	return pid
}

func TestTheStateLockIsHeldUntilADirectoryChildThatOutlivesItsParentExits(t *testing.T) {
	store := newMemRecordStore(t)
	lock, err := store.lock()
	if err != nil {
		t.Fatal(err)
	}
	pid := startOutlivingChild(t, lock)
	lock.release()
	if _, err = store.lock(); !errors.Is(err, errInstallBusy) {
		t.Fatalf("the lock was taken while a child of the install still ran: %v", err)
	}
	if err = unix.Kill(pid, unix.SIGKILL); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		again, e := store.lock()
		if e == nil {
			again.release()
			return
		}
		if !errors.Is(e, errInstallBusy) || time.Now().After(deadline) {
			t.Fatalf("after the child exited: %v", e)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestACommandRunWithoutTheLockDoesNotKeepIt(t *testing.T) {
	store := newMemRecordStore(t)
	lock, err := store.lock()
	if err != nil {
		t.Fatal(err)
	}
	out, err := runCommand(nil, backgroundSleep)
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	t.Cleanup(func() { _ = unix.Kill(pid, unix.SIGKILL) })
	lock.release()
	again, err := store.lock()
	if err != nil {
		t.Fatalf("the lock was kept by a child that was not given it: %v", err)
	}
	again.release()
}

func TestAnExistingLockFileThatIsNotARootOwned0600RegularFileIsRefused(t *testing.T) {
	for name, prepare := range map[string]func(dir string){
		"a file others can read": func(dir string) {
			if err := os.WriteFile(filepath.Join(dir, stateLockName), nil, 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(filepath.Join(dir, stateLockName), 0644); err != nil {
				t.Fatal(err)
			}
		},
		"a file the group can write": func(dir string) {
			if err := os.WriteFile(filepath.Join(dir, stateLockName), nil, 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(filepath.Join(dir, stateLockName), 0620); err != nil {
				t.Fatal(err)
			}
		},
		"a read-only file": func(dir string) {
			if err := os.WriteFile(filepath.Join(dir, stateLockName), nil, 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(filepath.Join(dir, stateLockName), 0400); err != nil {
				t.Fatal(err)
			}
		},
		"a link": func(dir string) {
			target := filepath.Join(dir, "target")
			if err := os.WriteFile(target, nil, 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, filepath.Join(dir, stateLockName)); err != nil {
				t.Fatal(err)
			}
		},
		"a hard link": func(dir string) {
			target := filepath.Join(dir, "target")
			if err := os.WriteFile(target, nil, 0600); err != nil {
				t.Fatal(err)
			}
			if err := os.Link(target, filepath.Join(dir, stateLockName)); err != nil {
				t.Fatal(err)
			}
		},
		"a directory": func(dir string) {
			if err := os.Mkdir(filepath.Join(dir, stateLockName), 0700); err != nil {
				t.Fatal(err)
			}
		},
	} {
		fd, dir, owner := openLockTestDirectory(t)
		prepare(dir)
		if lock, err := lockStateFileIn(fd, owner); err == nil {
			lock.release()
			t.Errorf("%s: the lock was taken", name)
		}
	}
	fd, _, owner := openLockTestDirectory(t)
	if lock, err := lockStateFileIn(fd, owner+1); err == nil {
		lock.release()
		t.Error("a lock file of another owner was accepted")
	}
	lock, err := lockStateFileIn(fd, owner)
	if err != nil {
		t.Fatalf("a fresh lock file: %v", err)
	}
	lock.release()
	again, err := lockStateFileIn(fd, owner)
	if err != nil {
		t.Fatalf("a lock file this made: %v", err)
	}
	again.release()
}

func TestTheLockFileIsOpenedForReadingAndWriting(t *testing.T) {
	fd, _, owner := openLockTestDirectory(t)
	lock, err := lockStateFileIn(fd, owner)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.release()
	flags, err := unix.FcntlInt(lock.file.Fd(), unix.F_GETFL, 0)
	if err != nil || flags&unix.O_ACCMODE != unix.O_RDWR {
		t.Fatalf("flags %x %v", flags, err)
	}
}
