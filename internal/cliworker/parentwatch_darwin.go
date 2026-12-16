//go:build darwin

package cliworker

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

const watcherReadyWait = 5 * time.Second

const readyDescriptor = 3

func watchParent() error {
	return watchParentOf(os.Getppid(), os.Getpid(), syscall.Getpgrp(), os.Getppid)
}

func watchParentOf(parent, leader, group int, liveParent func() int) error {
	if group != leader {
		return errors.New("the helper does not lead its process group")
	}
	if parent <= 1 {
		return errors.New("the helper's parent is gone")
	}
	start, err := startTime(parent)
	if err != nil || liveParent() != parent {
		return errors.New("the helper's parent is gone")
	}
	leaderStart, err := startTime(leader)
	if err != nil {
		return errors.New("the helper's own start time is unknown")
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	defer null.Close()
	ready, signal, err := os.Pipe()
	if err != nil {
		return err
	}
	defer ready.Close()
	defer signal.Close()
	proc, err := os.StartProcess(exe, []string{exe, HelperArg, WatchArg, strconv.Itoa(parent), start, strconv.Itoa(leader), leaderStart}, &os.ProcAttr{
		Dir:   "/",
		Env:   []string{},
		Files: []*os.File{null, null, null, signal},
		Sys:   &syscall.SysProcAttr{Setsid: true},
	})
	if err != nil {
		return err
	}
	signal.Close()
	if err := ready.SetReadDeadline(time.Now().Add(watcherReadyWait)); err != nil {
		_ = proc.Kill()
		return err
	}
	var one [1]byte
	if _, err := ready.Read(one[:]); err != nil {
		_ = proc.Kill()
		return errors.New("the parent watch did not start")
	}
	return proc.Release()
}

func RunWatch() int {
	if len(os.Args) != 7 {
		return 2
	}
	parent, perr := strconv.Atoi(os.Args[3])
	leader, lerr := strconv.Atoi(os.Args[5])
	if perr != nil || lerr != nil || parent <= 1 || leader <= 1 {
		return 2
	}
	ready := os.NewFile(readyDescriptor, "ready")
	err := watchGroup(parent, os.Args[4], leader, os.Args[6], ready, killGroup)
	if err != nil {
		fmt.Fprintln(os.Stderr, "cli-helper: watching the parent:", err)
		return 2
	}
	return 0
}

func killGroup(pgid int) { _ = signalGroup(pgid, sigKill) }

const groupPoll = 100 * time.Millisecond

func watchGroup(parent int, parentStart string, leader int, leaderStart string, ready *os.File, end func(pgid int)) error {
	if parent <= 0 || leader <= 0 {
		return errors.New("invalid process id")
	}
	parentID, leaderID := uint64(parent), uint64(leader)
	endOriginal := func() {
		if now, err := startTime(leader); err == nil && now != leaderStart {
			return
		}
		end(leader)
	}
	kq, err := unix.Kqueue()
	if err != nil {
		return err
	}
	defer unix.Close(kq)
	leaderGone := false
	if err := watchExit(kq, leader); err != nil {
		if !errors.Is(err, unix.ESRCH) {
			return err
		}
		leaderGone = true
	}
	if err := watchExit(kq, parent); err != nil {
		if errors.Is(err, unix.ESRCH) {
			endOriginal()
			return nil
		}
		return err
	}
	if now, err := startTime(parent); err != nil || now != parentStart {
		endOriginal()
		return nil
	}
	if ready != nil {
		_, _ = ready.Write([]byte{1})
		ready.Close()
	}
	out := make([]unix.Kevent_t, 2)
	for {
		if leaderGone && !groupExists(leader) {
			return nil
		}
		var wait *unix.Timespec
		if leaderGone {
			t := unix.NsecToTimespec(groupPoll.Nanoseconds())
			wait = &t
		}
		n, err := unix.Kevent(kq, nil, out, wait)
		if errors.Is(err, unix.EINTR) {
			continue
		}
		if err != nil {
			return err
		}
		for _, ev := range out[:n] {
			if ev.Ident == parentID {
				endOriginal()
				return nil
			}
			leaderGone = leaderGone || ev.Ident == leaderID
		}
	}
}

func watchExit(kq, pid int) error {
	if pid <= 0 {
		return unix.EINVAL
	}
	ev := unix.Kevent_t{Ident: uint64(pid), Filter: unix.EVFILT_PROC, Flags: unix.EV_ADD | unix.EV_ONESHOT, Fflags: unix.NOTE_EXIT}
	for {
		_, err := unix.Kevent(kq, []unix.Kevent_t{ev}, nil, nil)
		if !errors.Is(err, unix.EINTR) {
			return err
		}
	}
}
