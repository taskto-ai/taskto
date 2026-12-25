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
	"strings"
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
	retry      time.Duration
	current    func() (string, error)
	resolve    func() (string, error)
	launch     func(id string) error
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
		retry:   30 * time.Second,
		current: state.readPointer,
		resolve: func() (string, error) { return state.resolvePair(true) },
		launch: func(id string) error {
			return launchProgram(filepath.Join(state.pairDir(id), userKeeperName), state.owner, id[pairHalf+1:])
		},
	}
}

func RunKeeper(state *NodeState) error {
	h := productionKeeperHost(state)
	if exe, err := os.Executable(); err == nil && strings.EqualFold(filepath.Base(exe), userLauncherName) {
		return runLauncher(h)
	}
	return runKeeper(context.Background(), h)
}

func runLauncher(h keeperHost) error {
	if err := h.privileges(); err != nil {
		return err
	}
	id, err := h.resolve()
	if err != nil {
		return err
	}
	return h.launch(id)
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
	logs := filepath.Join(h.state.Path, "logs")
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
	var lock *os.File
	err := whileBusy(ctx, winsec.ErrFolderBusy, func() (err error) {
		lock, err = policy.Lock(h.state.Path, keeperLockName)
		return err
	})
	if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return nil
	}
	if err != nil {
		return h.gaveUp(ctx, logs, err)
	}
	defer func() { _ = lock.Close() }()
	if h.stopRequested() {
		return nil
	}
	if err := whileBusy(ctx, windows.ERROR_SHARING_VIOLATION, func() error { return policy.EnsureDir(logs) }); err != nil {
		return h.gaveUp(ctx, logs, err)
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
			return h.launch(next)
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
		}
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
		wait = min(wait*2, h.limit)
	}
	return nil
}

func whileBusy(ctx context.Context, busy error, try func() error) error {
	for {
		err := try()
		if !errors.Is(err, busy) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(keeperStopPoll):
		}
	}
}

func (h keeperHost) gaveUp(ctx context.Context, logs string, err error) error {
	if ctx.Err() != nil {
		return nil
	}
	h.note(logs, err)
	return err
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
	if err == nil && id != own && h.state.verifyPair(id) == nil {
		return id, nil
	}
	return "", nil
}

func (h keeperHost) settle() bool {
	own := h.ownID()
	if !pairName.MatchString(own) || h.current == nil {
		return true
	}
	unlock, err := h.state.lockUpdate()
	if err != nil {
		return false
	}
	defer unlock()
	if id, err := h.current(); err != nil || id != own {
		return true
	}
	return h.state.prune(own)
}

func (h keeperHost) settleWhileRunning(exited <-chan struct{}) {
	retry := h.retry
	if retry <= 0 {
		retry = 30 * time.Second
	}
	timer := time.NewTimer(h.healthy)
	defer timer.Stop()
	for {
		select {
		case <-exited:
			return
		case <-timer.C:
		}
		if h.settle() {
			return
		}
		timer.Reset(retry)
	}
}

func processStamp(process windows.Handle, pid uint32) (uint64, error) {
	born, err := winproc.Identify(process, pid)
	if err != nil {
		return 0, err
	}
	return uint64(born.Created.HighDateTime)<<32 | uint64(born.Created.LowDateTime), nil
}

func processAlive(pid uint32, stamp uint64) bool {
	handle, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return false
	}
	defer func() { _ = windows.CloseHandle(handle) }()
	got, err := processStamp(handle, pid)
	if err != nil || got != stamp {
		return false
	}
	result, _ := windows.WaitForSingleObject(handle, 0)
	return result != windows.WAIT_OBJECT_0
}

func stopMarker() ([]byte, error) {
	pid := windows.GetCurrentProcessId()
	stamp, err := processStamp(windows.CurrentProcess(), pid)
	if err != nil {
		return nil, err
	}
	return fmt.Appendf(nil, "%d %d\n", pid, stamp), nil
}

func (h keeperHost) stopRequested() bool {
	file, err := h.state.policy().Open(h.state.Path, keeperStopName)
	if err != nil {
		return false
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, 64))
	if err != nil {
		return false
	}
	var pid uint32
	var stamp uint64
	if _, err := fmt.Sscanf(string(data), "%d %d", &pid, &stamp); err != nil {
		return false
	}
	return processAlive(pid, stamp)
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
	pid := windows.GetCurrentProcessId()
	stamp, err := processStamp(windows.CurrentProcess(), pid)
	if err != nil {
		return 0, errKeeperStart
	}
	root := os.Getenv("SystemRoot")
	cmd := exec.CommandContext(context.Background(), program, h.args...)
	cmd.Dir = h.state.Path
	cmd.Env = []string{
		"SystemRoot=" + root, "windir=" + root,
		parentPIDVar + "=" + strconv.FormatUint(uint64(pid), 10),
		parentBornVar + "=" + strconv.FormatUint(stamp, 10),
	}
	cmd.Stdout = &cappedWriter{w: log, left: keeperLogLimit}
	cmd.Stderr = cmd.Stdout
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	want := ""
	if own := h.ownID(); pairName.MatchString(own) && strings.EqualFold(filepath.Base(program), userProgramName) {
		want = own[:pairHalf]
	}
	if err := checkedStart(program, h.state.owner, want, cmd.Start); err != nil {
		switch {
		case missingProgram(err):
			return 0, errKeeperProgram
		case errors.Is(err, errPairHashes) || errors.Is(err, winsec.ErrName) || errors.Is(err, winsec.ErrObject) || errors.Is(err, winsec.ErrAccess):
			return 0, errKeeperUntrusted
		}
		return 0, errKeeperStart
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	exited := make(chan struct{})
	var settling sync.WaitGroup
	settling.Go(func() { h.settleWhileRunning(exited) })
	var waited error
	select {
	case waited = <-done:
	case <-ctx.Done():
		_ = cmd.Process.Kill()
		waited = <-done
	}
	close(exited)
	settling.Wait()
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
		held := errors.Is(err, windows.ERROR_SHARING_VIOLATION)
		if !held && !errors.Is(err, winsec.ErrFolderBusy) {
			return nil, err
		}
		if time.Now().After(deadline) {
			if held {
				return nil, errKeeperStillRunning
			}
			return nil, err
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
	marker, err := stopMarker()
	if err != nil {
		return nil, err
	}
	_ = policy.Remove(h.state.Path, keeperStopName)
	if err := policy.WriteNew(h.state.Path, keeperStopName, marker); err != nil {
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

func keeperRunning(h keeperHost) (bool, error) {
	lock, err := h.state.policy().Lock(h.state.Path, keeperLockName)
	if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return false, lock.Close()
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
