package nodes

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/privcheck"
	"taskto.ai/taskto/internal/winproc"
	"taskto.ai/taskto/internal/winsec"
)

const (
	keeperLockName   = "keeper.lock"
	keeperStopName   = "keeper.stop"
	keeperLogName    = "node.log"
	keeperOldLogName = "node.old.log"
	keeperLogLimit   = 256 << 10
	keeperStopWait   = 10 * time.Second
	keeperStopPoll   = 100 * time.Millisecond
	keeperStartTries = 5
	parentPIDVar     = "TASKTO_PARENT_PID"
	parentBornVar    = "TASKTO_PARENT_BORN"
	ExitPermanent    = 78
)

type keeperHost struct {
	state      *NodeState
	privileges func() error
	program    func() (string, error)
	args       []string
	wait       time.Duration
	first      time.Duration
	limit      time.Duration
	healthy    time.Duration
	current    func() (string, error)
	launch     func(keeper string) error
	entry      runEntry
}

func productionKeeperHost(state *NodeState) keeperHost {
	return keeperHost{
		state:      state,
		privileges: func() error { return privcheck.Ordinary(windows.GetCurrentProcessToken()) },
		program: func() (string, error) {
			exe, err := os.Executable()
			if err != nil {
				return "", err
			}
			return filepath.Join(filepath.Dir(exe), userProgramName), nil
		},
		args:    []string{"node", "serve"},
		wait:    keeperStopWait,
		first:   time.Second,
		limit:   30 * time.Second,
		healthy: time.Minute,
		current: state.readPointer,
		launch:  launchKeeper,
		entry:   productionRunEntry(),
	}
}

func RunKeeper(state *NodeState) error {
	return runKeeper(context.Background(), productionKeeperHost(state))
}

var (
	errKeeperStillRunning = errors.New("the keeper did not stop in time")
	errKeeperProgram      = errors.New("the node program is missing")
	errKeeperUntrusted    = errors.New("the node program is not a trusted program of this account")
	errKeeperRefused      = errors.New("the node refused to run")
	errKeeperLog          = errors.New("the node log cannot be written")
	errKeeperStart        = errors.New("the node program could not be started")
)

func runKeeper(parent context.Context, h keeperHost) error {
	if err := h.privileges(); err != nil {
		return err
	}
	policy := h.state.policy()
	lock, err := policy.Lock(h.state.Path, keeperLockName)
	if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = lock.Close() }()
	if h.stopRequested() {
		return nil
	}
	ctx, cancel := context.WithCancel(parent)
	var watching sync.WaitGroup
	defer func() {
		cancel()
		watching.Wait()
	}()
	watching.Go(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(keeperStopPoll):
			}
			if h.stopRequested() {
				cancel()
				return
			}
		}
	})
	logs := filepath.Join(h.state.Path, "logs")
	if err := policy.EnsureDir(logs); err != nil {
		return err
	}
	wait := h.first
	failures := 0
	for ctx.Err() == nil {
		next, err := h.startTarget()
		if err != nil {
			h.note(logs, err)
			return err
		}
		if next != "" {
			_ = lock.Close()
			return h.launch(filepath.Join(h.state.binDir(), next, userKeeperName))
		}
		ran, err := h.runNode(ctx, logs)
		switch {
		case errors.Is(err, errKeeperStart):
			failures++
			if failures < keeperStartTries {
				err = nil
			}
		case err == nil && ran >= h.healthy:
			failures = 0
		}
		if err != nil {
			h.note(logs, err)
			return err
		}
		if ran >= h.healthy {
			wait = h.first
			h.settle()
		}
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
		wait = min(wait*2, h.limit)
	}
	return nil
}

func (h keeperHost) ownID() string {
	program, err := h.program()
	if err != nil {
		return ""
	}
	return filepath.Base(filepath.Dir(program))
}

func (h keeperHost) startTarget() (string, error) {
	own := h.ownID()
	if !pairName.MatchString(own) || h.current == nil {
		return "", nil
	}
	if err := h.state.verifyPair(own); err != nil {
		return "", errKeeperUntrusted
	}
	id, err := h.current()
	if err != nil || id == own || h.state.verifyPair(id) != nil {
		return "", nil
	}
	return id, nil
}

func (h keeperHost) settle() {
	own := h.ownID()
	if !pairName.MatchString(own) || h.current == nil {
		return
	}
	unlock, err := h.state.lockUpdate()
	if err != nil {
		return
	}
	defer unlock()
	if id, err := h.current(); err != nil || id != own {
		return
	}
	if h.entry.path != "" && h.entry.set(h.state.runValue(own)) != nil {
		return
	}
	h.state.prune(own)
}

func (h keeperHost) stopRequested() bool {
	_, err := os.Lstat(filepath.Join(h.state.Path, keeperStopName))
	return err == nil
}

func (h keeperHost) note(logs string, reason error) {
	log, err := openKeeperLog(logs)
	if err != nil {
		return
	}
	defer func() { _ = log.Close() }()
	_, _ = fmt.Fprintf(log, "keeper stopped: %s\n", reason)
}

type cappedWriter struct {
	w    io.Writer
	left int
}

func (c *cappedWriter) Write(p []byte) (int, error) {
	if c.left <= 0 {
		return len(p), nil
	}
	n := min(len(p), c.left)
	c.left -= n
	if _, err := c.w.Write(p[:n]); err != nil {
		return 0, err
	}
	return len(p), nil
}

func openKeeperLog(dir string) (*os.File, error) {
	path := filepath.Join(dir, keeperLogName)
	if info, err := os.Lstat(path); err == nil && info.Size() > keeperLogLimit {
		if err := os.Rename(path, filepath.Join(dir, keeperOldLogName)); err != nil {
			return nil, err
		}
	}
	return os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
}

func missingProgram(err error) bool {
	return errors.Is(err, os.ErrNotExist) || errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND)
}

func (h keeperHost) runNode(ctx context.Context, logs string) (time.Duration, error) {
	started := time.Now()
	program, err := h.program()
	if err != nil {
		return 0, errKeeperProgram
	}
	log, err := openKeeperLog(logs)
	if err != nil {
		return 0, errKeeperLog
	}
	defer func() { _ = log.Close() }()
	born, err := winproc.Identify(windows.CurrentProcess(), windows.GetCurrentProcessId())
	if err != nil {
		return 0, errKeeperStart
	}
	root := os.Getenv("SystemRoot")
	cmd := exec.CommandContext(context.Background(), program, h.args...)
	cmd.Dir = h.state.Path
	cmd.Env = []string{
		"SystemRoot=" + root, "windir=" + root,
		parentPIDVar + "=" + strconv.FormatUint(uint64(born.PID), 10),
		parentBornVar + "=" + strconv.FormatUint(uint64(born.Created.HighDateTime)<<32|uint64(born.Created.LowDateTime), 10),
	}
	cmd.Stdout = &cappedWriter{w: log, left: keeperLogLimit}
	cmd.Stderr = cmd.Stdout
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	if err := winsec.WithProgram(program, h.state.owner, cmd.Start); err != nil {
		switch {
		case missingProgram(err):
			return 0, errKeeperProgram
		case errors.Is(err, winsec.ErrName) || errors.Is(err, winsec.ErrObject) || errors.Is(err, winsec.ErrAccess):
			return 0, errKeeperUntrusted
		}
		return 0, errKeeperStart
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	var waited error
	select {
	case waited = <-done:
	case <-ctx.Done():
		_ = cmd.Process.Kill()
		waited = <-done
	}
	var exit *exec.ExitError
	if errors.As(waited, &exit) && exit.ExitCode() == ExitPermanent {
		return time.Since(started), errKeeperRefused
	}
	return time.Since(started), nil
}

func waitKeeperLock(policy winsec.Private, dir, name string, within time.Duration) (*os.File, error) {
	deadline := time.Now().Add(within)
	for {
		lock, err := policy.Lock(dir, name)
		if err == nil {
			return lock, nil
		}
		if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
			return nil, err
		}
		if time.Now().After(deadline) {
			return nil, errKeeperStillRunning
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func lockKeeper(h keeperHost) (func(), error) {
	policy := h.state.policy()
	lock, err := policy.Lock(h.state.Path, keeperLockName)
	if err == nil {
		return func() { _ = lock.Close() }, nil
	}
	if !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return nil, err
	}
	if h.stopRequested() {
		_ = policy.Remove(h.state.Path, keeperStopName)
	}
	if err := policy.WriteNew(h.state.Path, keeperStopName, nil); err != nil {
		return nil, err
	}
	within := h.wait
	if within <= 0 {
		within = keeperStopWait
	}
	lock, err = waitKeeperLock(policy, h.state.Path, keeperLockName, within)
	_ = policy.Remove(h.state.Path, keeperStopName)
	if err != nil {
		return nil, err
	}
	return func() { _ = lock.Close() }, nil
}

func keeperRunning(h keeperHost) bool {
	lock, err := h.state.policy().Lock(h.state.Path, keeperLockName)
	if err != nil {
		return errors.Is(err, windows.ERROR_SHARING_VIOLATION)
	}
	_ = lock.Close()
	return false
}

func watchKeeperParent(parent context.Context, getenv func(string) string) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	pidText, bornText := getenv(parentPIDVar), getenv(parentBornVar)
	if pidText == "" && bornText == "" {
		return ctx, cancel
	}
	pid, pidErr := strconv.ParseUint(pidText, 10, 32)
	born, bornErr := strconv.ParseUint(bornText, 10, 64)
	if pidErr != nil || bornErr != nil {
		cancel()
		return ctx, cancel
	}
	handle, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		cancel()
		return ctx, cancel
	}
	identity, err := winproc.Identify(handle, uint32(pid))
	if err != nil || uint64(identity.Created.HighDateTime)<<32|uint64(identity.Created.LowDateTime) != born {
		_ = windows.CloseHandle(handle)
		cancel()
		return ctx, cancel
	}
	go func() {
		defer func() { _ = windows.CloseHandle(handle) }()
		for ctx.Err() == nil {
			if result, _ := windows.WaitForSingleObject(handle, 100); result == windows.WAIT_OBJECT_0 {
				cancel()
				return
			}
		}
	}()
	return ctx, cancel
}
