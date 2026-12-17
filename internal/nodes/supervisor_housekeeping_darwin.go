package nodes

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

const logWatchInterval = time.Second

var errSupervisorFile = errors.New("a file of the supervisor is not a regular file of the expected owner")

type housekeeping struct {
	log      string
	owner    uint32
	outputs  []int
	interval time.Duration
	report   func(error)
}

func startHousekeeping(ctx context.Context) (func(), error) {
	h := housekeeping{
		log:      productionDaemonPaths().log,
		owner:    installOwnerUID,
		outputs:  []int{unix.Stdout, unix.Stderr},
		interval: logWatchInterval,
		report:   func(err error) { _, _ = fmt.Fprintf(os.Stderr, "taskto node supervise: %v\n", err) },
	}
	return h.start(ctx)
}

func openOwnedFile(path string, owner uint32, flags int, mode uint32) (int, error) {
	fd, err := unix.Open(path, flags|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, mode)
	if err != nil {
		return -1, err
	}
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 || st.Uid != owner {
		_ = unix.Close(fd)
		return -1, errSupervisorFile
	}
	flags, err = unix.FcntlInt(uintptr(fd), unix.F_GETFL, 0)
	if err == nil {
		_, err = unix.FcntlInt(uintptr(fd), unix.F_SETFL, flags&^unix.O_NONBLOCK)
	}
	if err != nil {
		_ = unix.Close(fd)
		return -1, err
	}
	return fd, nil
}

func (h housekeeping) redirect() (logFile, error) {
	fd, err := openOwnedFile(h.log, h.owner, unix.O_WRONLY|unix.O_APPEND|unix.O_CREAT, logFileMode)
	if err != nil {
		return logFile{}, fmt.Errorf("open the log: %w", err)
	}
	defer func() { _ = unix.Close(fd) }()
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return logFile{}, fmt.Errorf("open the log: %w", err)
	}
	for _, output := range h.outputs {
		if err := unix.Dup2(fd, output); err != nil {
			return logFile{}, fmt.Errorf("redirect to the log: %w", err)
		}
	}
	return logFile{dev: st.Dev, ino: st.Ino}, nil
}

type logFile struct {
	dev int32
	ino uint64
}

func (h housekeeping) rotated(open logFile) bool {
	var st unix.Stat_t
	if err := unix.Lstat(h.log, &st); err != nil {
		return true
	}
	return st.Dev != open.dev || st.Ino != open.ino
}

func (h housekeeping) start(ctx context.Context) (func(), error) {
	open, err := h.redirect()
	if err != nil {
		return nil, err
	}
	stop := make(chan struct{})
	var group sync.WaitGroup
	group.Add(1)
	go func() {
		defer group.Done()
		tick := time.NewTicker(h.interval)
		defer tick.Stop()
		failed := false
		for {
			select {
			case <-tick.C:
				if !h.rotated(open) {
					continue
				}
				next, err := h.redirect()
				if err != nil {
					if !failed {
						h.report(err)
					}
					failed = true
					continue
				}
				open, failed = next, false
			case <-stop:
				return
			case <-ctx.Done():
				return
			}
		}
	}()
	return func() {
		close(stop)
		group.Wait()
	}, nil
}
