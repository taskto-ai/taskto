package nodes

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/nodes/update"
	"taskto.ai/taskto/internal/winsec"
)

const (
	updateLockName          = "update.lock"
	updateKeeperStagedName  = "taskto-node.new"
	binDirName              = "bin"
	updateRequestReadBudget = updateRequestMax + 1
)

var errUpdateBusy = errors.New("another install, update or uninstall is running")

func (s *NodeState) binDir() string { return filepath.Join(s.Path, binDirName) }

func (s *NodeState) lockUpdate() (func(), error) {
	lock, err := s.policy().Lock(s.Path, updateLockName)
	if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return nil, errUpdateBusy
	}
	if err != nil {
		return nil, err
	}
	return func() { _ = lock.Close() }, nil
}

func writeUpdateRequest(state *NodeState, r updateRequest) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return state.policy().Replace(state.Path, updateRequestName, data)
}

func programBusy(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}

func mayBeBeingReplaced(err error) bool {
	if errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		return true
	}
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) && !errors.Is(err, winsec.ErrAccess) && !errors.Is(err, winsec.ErrName) && !errors.Is(err, winsec.ErrObject)
}

func readUpdateRequest(state *NodeState) (updateRequest, bool, error) {
	file, err := state.policy().Open(state.Path, updateRequestName)
	if notThere(err) || mayBeBeingReplaced(err) {
		return updateRequest{}, false, nil
	}
	if err != nil {
		return updateRequest{}, true, fmt.Errorf("the update request is not a private file of this account: %w", err)
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, updateRequestReadBudget))
	if err != nil || len(data) > updateRequestMax {
		return updateRequest{}, true, errors.New("the update request is not a small file of this account")
	}
	r, err := decodeUpdateRequest(data)
	return r, true, err
}

func (s *NodeState) installedCopyRuns() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	running, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return false
	}
	active, err := s.activePath(userProgramName)
	if err != nil {
		return false
	}
	installed, err := filepath.EvalSymlinks(active)
	return err == nil && strings.EqualFold(running, installed)
}

func productionNodeUpdater(state *NodeState, report func(string), quiesce func() (func(), bool)) *nodeUpdater {
	return &nodeUpdater{
		request: func() (updateRequest, bool, error) { return readUpdateRequest(state) },
		clear:   func() { _ = state.policy().Remove(state.Path, updateRequestName) },
		program: state.openTarget,
		busy:    programBusy,
		source:  update.NewSource,
		mode: func() string {
			settings, err := LoadNodeSettings(state)
			if err != nil || settings.Updates == "" {
				return UpdateAuto
			}
			return settings.Updates
		},
		running:  NodeVersion,
		quiesce:  quiesce,
		lock:     state.lockUpdate,
		inCopy:   state.installedCopyRuns,
		report:   report,
		poll:     updatePoll,
		every:    updateEvery,
		first:    jitterWithin(updateFirstWithin),
		idleWait: updateIdleWait,
	}
}

type userUpdateHost struct {
	userHost
	running   string
	out       io.Writer
	source    func() (update.Source, error)
	confirm   func(question string) bool
	terminal  func() bool
	step      func(string) error
	installed func() (string, error)
}

func updateUserOn(ctx context.Context, h userUpdateHost, checkOnly bool) error {
	if err := h.refuse(); err != nil {
		return err
	}
	src, err := h.source()
	if err != nil {
		return err
	}
	rel, consent, proceed, err := offerUpdate(ctx, src, h.running, checkOnly, h.out, h.terminal, h.confirm)
	if err != nil || !proceed {
		return err
	}
	return h.install(ctx, src, rel, consent)
}

func (h userUpdateHost) install(ctx context.Context, src update.Source, rel update.Release, consent string) error {
	if _, err := h.checkedStore(); err != nil {
		return err
	}
	unlock, err := h.state.lockUpdate()
	if err != nil {
		return err
	}
	defer unlock()
	if err := h.state.policy().CheckDir(h.state.binDir()); notThere(err) {
		return errUpdateNoProgram
	} else if err != nil {
		return err
	}
	if _, err := h.state.readPointer(); err != nil {
		return errUpdateNoProgram
	}
	installedVersion, err := h.installed()
	if err != nil {
		return fmt.Errorf("the installed program's version could not be read: %w", err)
	}
	if verdict, err := update.Judge(installedVersion, rel); err != nil || verdict != update.Newer {
		if err == nil {
			_, err = fmt.Fprintf(h.out, "The installed program is %s: nothing to update.\n", installedVersion)
		}
		return err
	}
	releaseServe, err := h.lockServe()
	if errors.Is(err, errServeRunning) {
		if err := writeUpdateRequest(h.state, updateRequest{Version: rel.Version, Consent: consent}); err != nil {
			return err
		}
		_, err = fmt.Fprintf(h.out, "Asked the running node to install %s when no turn is running (at most 6 hours). It restarts itself.\n", rel.Version)
		return err
	}
	if err != nil {
		return err
	}
	defer releaseServe()
	target, err := h.state.openTarget()
	if err != nil {
		return err
	}
	defer target.Close()
	staged, err := src.Stage(ctx, rel, target.Root())
	if err != nil {
		return err
	}
	if err := target.Install(staged, h.step); err != nil {
		return err
	}
	_, err = fmt.Fprintf(h.out, "Updated to %s. No node was running: it starts with the keeper, or run taskto node serve. The previous programs are removed after the new ones have run for a minute.\n", rel.Version)
	return err
}

func consoleTerminal() bool {
	for _, h := range []windows.Handle{windows.Stdin, windows.Stdout} {
		var mode uint32
		if windows.GetConsoleMode(h, &mode) != nil {
			return false
		}
	}
	return true
}

func AdmitUser() error { return productionUserHost(&NodeState{}).refuse() }

func UpdateUserNode(running string, checkOnly bool, in io.Reader, out io.Writer) error {
	return updateUserEntry(AdmitUser, OpenNodeState, running, checkOnly, in, out)
}

func updateUserEntry(admit func() error, open func() (*NodeState, error), running string, checkOnly bool, in io.Reader, out io.Writer) error {
	if err := admit(); err != nil {
		return err
	}
	state, err := open()
	if err != nil {
		return err
	}
	defer func() { _ = state.Close() }()
	reader := bufio.NewReader(in)
	return updateUserOn(context.Background(), userUpdateHost{
		userHost: productionUserHost(state),
		running:  running,
		out:      out,
		source:   update.NewSource,
		terminal: consoleTerminal,
		confirm: func(question string) bool {
			_, _ = fmt.Fprintf(out, "%s [y/N] ", question)
			line, _ := reader.ReadString('\n')
			answer := strings.ToLower(strings.TrimSpace(line))
			return answer == "y" || answer == "yes"
		},
		installed: func() (string, error) {
			program, err := state.activePath(userProgramName)
			if err != nil {
				return "", err
			}
			var version string
			err = winsec.WithProgram(program, state.owner, func() (err error) {
				version, err = programVersion(program)
				return err
			})
			return version, err
		},
	}, checkOnly)
}
