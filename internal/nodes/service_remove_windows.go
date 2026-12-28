package nodes

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"taskto.ai/taskto/internal/nodeactivity"
	"taskto.ai/taskto/internal/nodejobs"
	"taskto.ai/taskto/internal/shellterm"
	"taskto.ai/taskto/internal/winsec"
)

type serviceRemover struct {
	protected func() error
	entry     runEntry
	open      func() (*NodeState, error)
	installer func(*NodeState) userInstaller
	working   func(*NodeState) ([]nodeactivity.Item, error)
	workWait  time.Duration
}

func productionServiceRemover(out func(string)) serviceRemover {
	return serviceRemover{
		protected: refuseProtectedInstall,
		entry:     productionRunEntry(),
		open:      OpenNodeState,
		installer: func(state *NodeState) userInstaller { return productionInstaller(state, out) },
		working:   workOfThisNode,
		workWait:  workEndsWithin,
	}
}

func workOfThisNode(state *NodeState) ([]nodeactivity.Item, error) {
	return gatherWork(
		state.sessionWork,
		countedWork(nodeactivity.Job, nodejobs.Live, filepath.Join(state.Path, "jobs")),
		countedWork(nodeactivity.Terminal, shellterm.Live, filepath.Join(state.Path, "terminals")),
		func() ([]nodeactivity.Item, error) { return liveBrowsers(state.Path) },
	)
}

func LiveWork() ([]nodeactivity.Item, error) {
	root, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(filepath.Join(root, "taskto", "node")); errors.Is(err, fs.ErrNotExist) {
		return []nodeactivity.Item{}, nil
	}
	state, err := OpenNodeState()
	if err != nil {
		return nil, err
	}
	defer func() { _ = state.Close() }()
	return workOfThisNode(state)
}

func (s *NodeState) serves() (bool, error) {
	lock, err := waitKeeperLock(s.policy(), s.Path, serveLockName, 0)
	if errors.Is(err, errKeeperStillRunning) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return false, lock.Close()
}

func (s *NodeState) sessionWork() ([]nodeactivity.Item, error) {
	var text strings.Builder
	for _, name := range []string{"session.old", "session.log"} {
		data, err := s.readSessionLog(name)
		if err != nil && !notThere(err) {
			return nil, err
		}
		text.Write(data)
	}
	open := openInSession(text.String())
	if len(open) == 0 {
		return nil, nil
	}
	if serving, err := s.serves(); err != nil || !serving {
		return nil, err
	}
	return open, nil
}

func (s *NodeState) readSessionLog(name string) (data []byte, err error) {
	err = winsec.WaitShared(func() error {
		file, err := s.policy().Open(filepath.Join(s.Path, "logs"), name)
		if err != nil {
			return err
		}
		defer func() { _ = file.Close() }()
		data, err = io.ReadAll(io.LimitReader(file, sessionLogLimit))
		return err
	})
	return data, err
}

func openInSession(log string) []nodeactivity.Item {
	turns, signIns := 0, 0
	for line := range strings.Lines(log) {
		_, event, _ := strings.Cut(strings.TrimSpace(line), " ")
		switch event {
		case "started", "ended":
			turns, signIns = 0, 0
		case "turn-start":
			turns++
		case "turn-finished", "turn-failed", "turn-stopped":
			turns = max(0, turns-1)
		case "login-start":
			signIns++
		case "login-finished", "login-failed", "login-stopped":
			signIns = max(0, signIns-1)
		}
	}
	var open []nodeactivity.Item
	for range turns {
		open = append(open, nodeactivity.Item{Kind: nodeactivity.Turn})
	}
	for range signIns {
		open = append(open, nodeactivity.Item{Kind: nodeactivity.SignIn})
	}
	return open
}

func (r serviceRemover) state() (ServiceState, error) {
	if err := r.protected(); errors.Is(err, errUserModeProtected) {
		return ServiceProtected, nil
	} else if err != nil {
		return "", err
	}
	_, err := r.entry.get()
	if errors.Is(err, registry.ErrNotExist) {
		return ServiceNone, nil
	}
	if err != nil && !errors.Is(err, registry.ErrUnexpectedType) {
		return "", err
	}
	return ServiceUser, nil
}

func (r serviceRemover) status() (ServiceStatus, error) {
	found, err := r.state()
	status := ServiceStatus{State: found, Running: []nodeactivity.Item{}}
	if err != nil || found != ServiceUser {
		return status, err
	}
	state, err := r.open()
	if err != nil {
		return status, err
	}
	defer func() { _ = state.Close() }()
	if running, err := keeperRunning(keeperHost{state: state}); err == nil {
		status.Active = running
	}
	status.Running, err = r.working(state)
	return status, err
}

func (r serviceRemover) remove(out func(string)) error {
	switch found, err := r.state(); {
	case err != nil:
		return err
	case found == ServiceProtected:
		return errUserModeProtected
	case found == ServiceNone:
		out(serviceGoneText)
		return nil
	}
	state, err := r.open()
	if err != nil {
		return err
	}
	defer func() { _ = state.Close() }()
	i := r.installer(state)
	if value, err := i.entry.get(); err != nil || value != i.value() {
		return errServiceForeign
	}
	if err := refuseWhileWorking(func() ([]nodeactivity.Item, error) { return r.working(state) }, r.workWait); err != nil {
		return err
	}
	if err := i.removeService(); err != nil {
		return fmt.Errorf("%w. The pairing is kept: run this again to finish", err)
	}
	out(serviceKeptText)
	return nil
}

func isInstalledProgram(name string) bool {
	return pairName.MatchString(name) || name == pointerName || name == userLauncherName || strings.HasPrefix(name, stagingPrefix)
}

func (i userInstaller) removeService() error {
	release, err := i.stopNode()
	if err != nil {
		return err
	}
	defer release()
	if err := i.mark("stopped"); err != nil {
		return err
	}
	if err := i.state.policy().Remove(i.state.Path, updateRequestName); err != nil && !notThere(err) {
		return err
	}
	if err := i.mark("request removed"); err != nil {
		return err
	}
	if err := i.removePrograms(isInstalledProgram); err != nil {
		return err
	}
	_ = windows.RemoveDirectory(windows.StringToUTF16Ptr(i.binDir()))
	if err := i.mark("programs removed"); err != nil {
		return err
	}
	return i.entry.remove()
}

func UserServiceStatus() (ServiceStatus, error) {
	return productionServiceRemover(func(string) {}).status()
}

func RemoveUserService(out io.Writer) error {
	say := func(line string) { _, _ = fmt.Fprintln(out, line) }
	return productionServiceRemover(say).remove(say)
}
