package nodes

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"

	"golang.org/x/sys/unix"
)

const supervisorPIDName = "supervisor.pid"

var errSupervisorFile = errors.New("a file of the supervisor is not a regular file of the expected owner")

type housekeeping struct {
	log     string
	pidFile string
	owner   uint32
	outputs []int
	report  func(error)
}

func startHousekeeping(ctx context.Context, controlDir string) (func(), error) {
	h := housekeeping{
		log:     productionDaemonPaths().log,
		pidFile: filepath.Join(controlDir, supervisorPIDName),
		owner:   installOwnerUID,
		outputs: []int{unix.Stdout, unix.Stderr},
		report:  func(err error) { _, _ = fmt.Fprintf(os.Stderr, "taskto node supervise: %v\n", err) },
	}
	return h.start(ctx)
}

func openOwnedFile(path string, owner uint32, flags int, mode uint32) (int, error) {
	fd, err := unix.Open(path, flags|unix.O_NOFOLLOW|unix.O_CLOEXEC, mode)
	if err != nil {
		return -1, err
	}
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Nlink != 1 || st.Uid != owner {
		_ = unix.Close(fd)
		return -1, errSupervisorFile
	}
	return fd, nil
}

func (h housekeeping) redirect() error {
	fd, err := openOwnedFile(h.log, h.owner, unix.O_WRONLY|unix.O_APPEND|unix.O_CREAT, logFileMode)
	if err != nil {
		return fmt.Errorf("open the log: %w", err)
	}
	defer func() { _ = unix.Close(fd) }()
	for _, output := range h.outputs {
		if err := unix.Dup2(fd, output); err != nil {
			return fmt.Errorf("redirect to the log: %w", err)
		}
	}
	return nil
}

func (h housekeeping) writePID() error {
	fd, err := openOwnedFile(h.pidFile, h.owner, unix.O_WRONLY|unix.O_CREAT|unix.O_TRUNC, 0600)
	if err != nil {
		return fmt.Errorf("write the supervisor's pid: %w", err)
	}
	file := os.NewFile(uintptr(fd), supervisorPIDName)
	_, err = file.WriteString(strconv.Itoa(os.Getpid()) + "\n")
	return errors.Join(err, file.Close())
}

func (h housekeeping) start(ctx context.Context) (func(), error) {
	if err := h.redirect(); err != nil {
		return nil, err
	}
	if err := h.writePID(); err != nil {
		return nil, err
	}
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	stop := make(chan struct{})
	var group sync.WaitGroup
	group.Add(1)
	go func() {
		defer group.Done()
		for {
			select {
			case <-hup:
				if err := h.redirect(); err != nil {
					h.report(err)
				}
			case <-stop:
				return
			case <-ctx.Done():
				return
			}
		}
	}()
	return func() {
		signal.Stop(hup)
		close(stop)
		group.Wait()
		_ = unix.Unlink(h.pidFile)
	}, nil
}
