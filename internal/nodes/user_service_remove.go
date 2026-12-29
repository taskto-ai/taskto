//go:build linux || darwin

package nodes

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/nodeactivity"
	"taskto.ai/taskto/internal/nodejobs"
	"taskto.ai/taskto/internal/shellterm"
)

const serviceEndsWithin = 30 * time.Second

type serviceRemover struct {
	userServiceHost
	working  func(state string) ([]nodeactivity.Item, error)
	workWait time.Duration
	endWait  time.Duration
	done     func(step string) error
}

func productionServiceRemover(out io.Writer) (serviceRemover, error) {
	h, err := productionUserServiceHost(out)
	return serviceRemover{userServiceHost: h, working: workOfThisNode, workWait: workEndsWithin, endWait: serviceEndsWithin}, err
}

func workOfThisNode(state string) ([]nodeactivity.Item, error) {
	return gatherWork(
		func() ([]nodeactivity.Item, error) { return cliworker.LiveOnNode(state) },
		countedWork(nodeactivity.Terminal, shellterm.Live, filepath.Join(state, "terminals")),
		func() ([]nodeactivity.Item, error) { return liveBrowsers(state) },
	)
}

func LiveWork() ([]nodeactivity.Item, error) {
	home, err := lookupHome(effectiveUID())
	if err != nil {
		return nil, err
	}
	return liveWorkIn(nodeStatePath(home))
}

func liveWorkIn(state string) ([]nodeactivity.Item, error) {
	return gatherWork(
		func() ([]nodeactivity.Item, error) { return workOfThisNode(state) },
		countedWork(nodeactivity.Job, nodejobs.Live, filepath.Join(state, "jobs")),
	)
}

func (h userServiceHost) unitPath() string {
	path := h.home
	for _, step := range h.backend.unitSteps() {
		path = filepath.Join(path, step.name)
	}
	return filepath.Join(path, h.backend.unitName())
}

func (h userServiceHost) serviceState() (ServiceState, error) {
	if h.euid() == 0 {
		return "", errUserRoot
	}
	if errors.Is(refuseProtectedInstall(h.marker), errUserModeProtected) {
		return ServiceProtected, nil
	}
	_, err := os.Lstat(h.unitPath())
	if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return ServiceNone, nil
	}
	if err != nil {
		return "", err
	}
	return ServiceUser, nil
}

func (r serviceRemover) status() (ServiceStatus, error) {
	state, err := r.serviceState()
	status := ServiceStatus{State: state, Running: []nodeactivity.Item{}}
	if err != nil || state != ServiceUser {
		return status, err
	}
	status.Active = r.backend.inspect().active
	status.Running, err = r.working(nodeStatePath(r.home))
	return status, err
}

func (h userServiceHost) ownUnit() error {
	dir, err := h.openSteps(h.backend.unitSteps(), false)
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	file, err := openUnitFile(dir, h.backend.unitName(), os.Getuid())
	if err != nil {
		return errServiceForeign
	}
	defer func() { _ = file.Close() }()
	want := h.backend.unit(h.programPath())
	got, err := io.ReadAll(io.LimitReader(file, int64(len(want))+1))
	if err != nil || !bytes.Equal(got, want) {
		return errServiceForeign
	}
	return nil
}

func waitServe(dir *os.File, within time.Duration) (func(), error) {
	deadline := time.Now().Add(within)
	for {
		release, err := lockServe(dir)
		if !errors.Is(err, errServeRunning) || time.Now().After(deadline) {
			return release, err
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (r serviceRemover) after(steps []userStep) []userStep {
	if r.done == nil {
		return steps
	}
	for i, step := range steps {
		steps[i].run = func() error {
			if err := step.run(); err != nil {
				return err
			}
			return r.done(step.name)
		}
	}
	return steps
}

func (r serviceRemover) remove() error {
	switch state, err := r.serviceState(); {
	case err != nil:
		return err
	case state == ServiceProtected:
		return errUserModeProtected
	case state == ServiceNone:
		_, err = fmt.Fprintln(r.out, serviceGoneText)
		return err
	}
	state, err := r.openState()
	if err != nil {
		return err
	}
	defer func() { _ = state.Close() }()
	dir, err := state.Root.Open(".")
	if err != nil {
		return err
	}
	defer func() { _ = dir.Close() }()
	unlock, err := lockNamed(dir, installLockName, errors.New("another install, update or uninstall is running"))
	if err != nil {
		return err
	}
	defer unlock()
	if err := r.ownUnit(); err != nil {
		return err
	}
	if err := refuseWhileWorking(func() ([]nodeactivity.Item, error) { return r.working(state.Path) }, r.workWait); err != nil {
		return err
	}
	release := func() {}
	defer func() { release() }()
	err = runUserSteps(r.after([]userStep{
		{"stop the service", r.backend.stop},
		{"wait for the node to end", func() error {
			held, err := waitServe(dir, r.endWait)
			if err == nil {
				release = held
			}
			return err
		}},
		{"remove the service's update request", func() error {
			if err := state.Root.Remove(updateRequestName); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			return nil
		}},
		{"remove the copy of the program", r.removeProgram},
		{"remove the service", r.removeUnit},
	}))
	if err != nil {
		return fmt.Errorf("%w. The pairing is kept: run this again to finish", err)
	}
	if err := r.backend.reload(); err != nil {
		_, _ = fmt.Fprintln(r.out, "The service manager could not be told; it forgets the service at your next sign-in:", err)
	}
	if _, err := fmt.Fprintln(r.out, serviceKeptText); err != nil {
		return err
	}
	if facts := r.backend.inspect(); facts.lingerApplies && facts.lingerOn {
		_, err = fmt.Fprintln(r.out, "Your programs may still run while you are signed out (linger), which other services may need. To end that too, run: loginctl disable-linger")
	}
	return err
}

func UserServiceStatus() (ServiceStatus, error) {
	r, err := productionServiceRemover(io.Discard)
	if err != nil {
		return ServiceStatus{}, err
	}
	return r.status()
}

func RemoveUserService(out io.Writer) error {
	r, err := productionServiceRemover(out)
	if err != nil {
		return err
	}
	return r.remove()
}
