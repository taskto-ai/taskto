package nodes

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

var ErrNodeNotProtected = errors.New("node process is not protected")

func ProtectNodeForHandoff() error {
	if err := CheckHandoffPolicy(); err != nil {
		return err
	}
	if err := unix.Prctl(unix.PR_SET_DUMPABLE, 0, 0, 0, 0); err != nil {
		return fmt.Errorf("%w: set dumpability: %w", ErrNodeNotProtected, err)
	}
	return checkNodeProtection(unix.PrctlRetInt, "/proc/self/task")
}

func checkNodeProtection(prctl func(int, uintptr, uintptr, uintptr, uintptr) (int, error), taskDir string) error {
	dumpable, err := prctl(unix.PR_GET_DUMPABLE, 0, 0, 0, 0)
	if err != nil || dumpable != 0 {
		return fmt.Errorf("%w: dumpability check", ErrNodeNotProtected)
	}
	return checkTaskTracers(taskDir, time.Time{}, time.Now)
}

func checkNodeThreadsUntraced(pid int32, deadline time.Time) error {
	return checkTaskTracers("/proc/"+strconv.Itoa(int(pid))+"/task", deadline, time.Now)
}

func checkTaskTracers(taskDir string, deadline time.Time, now func() time.Time) error {
	if err := checkScanDeadline(deadline, now); err != nil {
		return err
	}
	root, err := os.OpenRoot(taskDir)
	if err != nil {
		return fmt.Errorf("%w: open node threads: %w", ErrNodeNotProtected, err)
	}
	defer root.Close()
	if err := checkScanDeadline(deadline, now); err != nil {
		return err
	}
	tasks, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return fmt.Errorf("%w: list node threads: %w", ErrNodeNotProtected, err)
	}
	if len(tasks) == 0 {
		return ErrNodeNotProtected
	}
	for _, task := range tasks {
		if err := checkScanDeadline(deadline, now); err != nil {
			return err
		}
		if !task.IsDir() {
			return ErrNodeNotProtected
		}
		status, err := root.ReadFile(filepath.Join(task.Name(), "status"))
		if err != nil {
			return fmt.Errorf("%w: thread status: %w", ErrNodeNotProtected, err)
		}
		if err := checkTracerStatus(string(status)); err != nil {
			return err
		}
	}
	return nil
}

func checkScanDeadline(deadline time.Time, now func() time.Time) error {
	if !deadline.IsZero() && !now().Before(deadline) {
		return fmt.Errorf("%w: thread scan passed its deadline", ErrNodeNotProtected)
	}
	return nil
}

func checkTracerStatus(status string) error {
	found := false
	for _, line := range strings.Split(status, "\n") {
		if strings.HasPrefix(line, "TracerPid:") {
			if found || strings.TrimSpace(strings.TrimPrefix(line, "TracerPid:")) != "0" {
				return ErrNodeNotProtected
			}
			found = true
		}
	}
	if !found {
		return ErrNodeNotProtected
	}
	return nil
}
