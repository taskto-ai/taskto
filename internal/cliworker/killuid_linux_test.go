//go:build linux

package cliworker

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"
)

type sweeps struct{ uids []int }

func (s *sweeps) sweep(uid int) error {
	s.uids = append(s.uids, uid)
	return nil
}

func writeStatus(t *testing.T, pid, uid int) {
	t.Helper()
	dir := filepath.Join(procRoot, strconv.Itoa(pid))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	status := "Name:\tx\nState:\tS (sleeping)\nUid:\t" + strconv.Itoa(uid) + "\t" + strconv.Itoa(uid) + "\t1\t1\nThreads:\t1\n"
	if err := os.WriteFile(filepath.Join(dir, "status"), []byte(status), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestKillUIDStopsTheUIDBeforeItLooksAndAgainWhileAnyIsLeft(t *testing.T) {
	old := procRoot
	t.Cleanup(func() { procRoot = old })
	procRoot = t.TempDir()
	swept := &sweeps{}
	if err := killUID(1234567, 100*time.Millisecond, swept.sweep); err != nil {
		t.Fatal(err)
	}
	if len(swept.uids) != 1 || swept.uids[0] != 1234567 {
		t.Errorf("an empty look was trusted before the uid was swept: %v", swept.uids)
	}
	writeStatus(t, 5004300, 1234567)
	if err := killUID(1234567, 50*time.Millisecond, swept.sweep); !errors.Is(err, ErrBusy) {
		t.Errorf("a process that stays: %v", err)
	}
	if len(swept.uids) < 3 {
		t.Errorf("the uid was not swept again while a process stayed: %v", swept.uids)
	}
}

func TestKillUIDsSweepsOnlyUIDsInItsRangeAndNotThoseSkipped(t *testing.T) {
	old := procRoot
	t.Cleanup(func() { procRoot = old })
	procRoot = t.TempDir()
	swept := &sweeps{}
	for pid, uid := range map[int]int{5004400: 999, 5004401: 1000, 5004402: 1999, 5004403: 2000, 5004404: 1500, 5004405: 1501} {
		writeStatus(t, pid, uid)
	}
	n, err := killUIDs(1000, 2000, func(uid int) bool { return uid == 1500 }, swept.sweep)
	if err != nil || n != 3 {
		t.Fatalf("found %d, %v", n, err)
	}
	slices.Sort(swept.uids)
	if !slices.Equal(swept.uids, []int{1000, 1501, 1999}) {
		t.Errorf("swept %v", swept.uids)
	}
}

func TestKillUIDCountsOnlyAFullLookAsNoneLeft(t *testing.T) {
	old := procRoot
	t.Cleanup(func() { procRoot = old })
	swept := &sweeps{}
	const uid = 1234567

	procRoot = filepath.Join(t.TempDir(), "gone")
	if err := killUID(uid, 100*time.Millisecond, swept.sweep); err == nil {
		t.Error("with no list of the processes, none counted as left")
	}

	procRoot = t.TempDir()
	if err := os.MkdirAll(filepath.Join(procRoot, "5004242", "status"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := killUID(uid, 100*time.Millisecond, swept.sweep); err == nil {
		t.Error("a process whose state couldn't be read counted as none left")
	}

	if err := os.RemoveAll(filepath.Join(procRoot, "5004242")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(procRoot, "5004243"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(procRoot, "5004243", "status"), []byte("Name:\tsleep\nState:\tS (sleeping)\nUid:\t1000\t1000\t1000\t1000\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := killUID(uid, 100*time.Millisecond, swept.sweep); err != nil {
		t.Errorf("a full look with nothing of the uid: %v", err)
	}
}

func TestUIDOfStaysInRange(t *testing.T) {
	iso := &Isolation{UIDBase: 100000}
	for _, home := range []int64{0, -1, 5, firstHome - 1, maxHome} {
		if _, err := iso.uidOf(home); err == nil {
			t.Errorf("home %d was given a uid", home)
		}
	}
	if uid, err := iso.uidOf(firstHome + 5); err != nil || uid != 100000+firstHome+5 {
		t.Errorf("uidOf(firstHome+5) = %d %v", uid, err)
	}
}

func TestTheStartUpSweepCountsOnlyAFullLook(t *testing.T) {
	old := procRoot
	t.Cleanup(func() { procRoot = old })
	swept := &sweeps{}
	procRoot = filepath.Join(t.TempDir(), "gone")
	if _, err := killUIDs(1234567, 1<<32, nil, swept.sweep); err == nil {
		t.Error("with no list of the processes, the sweep counted as done")
	}
	procRoot = t.TempDir()
	if err := os.MkdirAll(filepath.Join(procRoot, "5004242", "status"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := killUIDs(1234567, 1<<32, nil, swept.sweep); err == nil {
		t.Error("a process whose state couldn't be read was left out of the sweep")
	}
}

func TestAZombieLeaderWithLiveThreadsCounts(t *testing.T) {
	old := procRoot
	t.Cleanup(func() { procRoot = old })
	procRoot = t.TempDir()
	for pid, c := range map[int]struct {
		state, threads string
		zombie         bool
	}{
		4250: {"Z (zombie)", "1", true},
		4251: {"Z (zombie)", "3", false},
		4252: {"S (sleeping)", "1", false},
	} {
		dir := filepath.Join(procRoot, strconv.Itoa(pid))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		status := "Name:\tx\nState:\t" + c.state + "\nUid:\t1000\t1000\t1000\t1000\nThreads:\t" + c.threads + "\n"
		if err := os.WriteFile(filepath.Join(dir, "status"), []byte(status), 0o600); err != nil {
			t.Fatal(err)
		}
		uid, zombie, err := procStatus(pid)
		if err != nil || uid != 1000 || zombie != c.zombie {
			t.Errorf("%s with %s threads: uid %d, zombie %v, %v; want zombie %v", c.state, c.threads, uid, zombie, err, c.zombie)
		}
	}
}
