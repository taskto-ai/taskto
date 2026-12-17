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
	requestNamesKeeper      = true
	updateLockName          = "update.lock"
	updateKeeperStagedName  = "taskto-node.new"
	binDirName              = "bin"
	updateRequestReadBudget = updateRequestMax + 1
)

var errUpdateBusy = errors.New("another install, update or uninstall is running")

func (s *NodeState) binDir() string { return filepath.Join(s.Path, binDirName) }

func (s *NodeState) openBin() (*os.Root, error) {
	dir := s.binDir()
	if err := s.policy().CheckDir(dir); err != nil {
		return nil, err
	}
	return os.OpenRoot(dir)
}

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

func newUpdateRequest(version string, staged update.Staged) updateRequest {
	return updateRequest{Version: version, SHA256: staged.Sums[updateStagedName], Keeper: staged.Sums[updateKeeperStagedName]}
}

func writeUpdateRequest(state *NodeState, r updateRequest) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return state.policy().Replace(state.Path, updateRequestName, data)
}

func readUpdateRequest(state *NodeState) (updateRequest, bool, error) {
	file, err := state.policy().Open(state.Path, updateRequestName)
	if notThere(err) {
		return updateRequest{}, false, nil
	}
	if err != nil {
		return updateRequest{}, true, errors.New("the update request is not a private file of this account")
	}
	defer func() { _ = file.Close() }()
	data, err := io.ReadAll(io.LimitReader(file, updateRequestReadBudget))
	if err != nil || len(data) > updateRequestMax {
		return updateRequest{}, true, errors.New("the update request is not a small file of this account")
	}
	r, err := decodeUpdateRequest(data)
	return r, true, err
}

func swapWindows(bin *os.Root, hook func(string) error, r updateRequest) error {
	return (update.Steps{Root: bin, Hook: hook}).SwapWindowsAll([]update.WindowsPair{
		{Current: userProgramName, Staged: updateStagedName, Want: r.SHA256},
		{Current: userKeeperName, Staged: updateKeeperStagedName, Want: r.Keeper},
	})
}

func (u *nodeUpdater) swap(bin *os.Root, request updateRequest) error {
	return swapWindows(bin, u.step, request)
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
	installed, err := filepath.EvalSymlinks(filepath.Join(s.binDir(), userProgramName))
	return err == nil && strings.EqualFold(running, installed)
}

func productionNodeUpdater(state *NodeState, report func(string), quiesce func() (func(), bool)) *nodeUpdater {
	return &nodeUpdater{
		request: func() (updateRequest, bool, error) { return readUpdateRequest(state) },
		clear:   func() { _ = state.policy().Remove(state.Path, updateRequestName) },
		program: state.openBin,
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
	rel, proceed, err := offerUpdate(ctx, src, h.running, checkOnly, h.out, h.terminal, h.confirm)
	if err != nil || !proceed {
		return err
	}
	return h.install(ctx, src, rel)
}

func (h userUpdateHost) install(ctx context.Context, src update.Source, rel update.Release) error {
	if _, err := h.checkedStore(); err != nil {
		return err
	}
	unlock, err := h.state.lockUpdate()
	if err != nil {
		return err
	}
	defer unlock()
	bin, err := h.state.openBin()
	if notThere(err) {
		return errUpdateNoProgram
	}
	if err != nil {
		return err
	}
	defer func() { _ = bin.Close() }()
	if _, err := bin.Lstat(userProgramName); err != nil {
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
	staged, err := src.Stage(ctx, rel, bin)
	if err != nil {
		return err
	}
	request := newUpdateRequest(rel.Version, staged)
	releaseServe, err := h.lockServe()
	if errors.Is(err, errServeRunning) {
		if err := writeUpdateRequest(h.state, request); err != nil {
			return err
		}
		_, err = fmt.Fprintf(h.out, "Asked the running node to install %s when no turn is running (at most 6 hours). It restarts itself.\n", rel.Version)
		return err
	}
	if err != nil {
		return err
	}
	defer releaseServe()
	if err := swapWindows(bin, h.step, request); err != nil {
		return err
	}
	_, err = fmt.Fprintf(h.out, "Updated to %s. The previous programs are kept as %s%s and %s%s until the new one has run for a minute. No node was running: it starts with the keeper, or run taskto node serve.\n", rel.Version, userProgramName, update.WindowsOldSufx, userKeeperName, update.WindowsOldSufx)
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

func UpdateUserNode(running string, checkOnly bool, in io.Reader, out io.Writer) error {
	state, err := OpenNodeState()
	if err != nil {
		return err
	}
	defer func() { _ = state.Close() }()
	reader := bufio.NewReader(in)
	program := filepath.Join(state.binDir(), userProgramName)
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
			var version string
			err := winsec.WithProgram(program, state.owner, func() (err error) {
				version, err = programVersion(program)
				return err
			})
			return version, err
		},
	}, checkOnly)
}
