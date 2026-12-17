//go:build linux || darwin

package nodes

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"taskto.ai/taskto/internal/nodes/update"
)

const requestNamesKeeper = false

func newUpdateRequest(version string, staged update.Staged) updateRequest {
	return updateRequest{Version: version, SHA256: staged.SHA256}
}

func swapUnix(bin *os.Root, hook func(string) error, want string) error {
	return (update.Steps{Root: bin, Hook: hook}).SwapUnix(userProgramName, updateStagedName, want)
}

func (u *nodeUpdater) swap(bin *os.Root, request updateRequest) error {
	return swapUnix(bin, u.step, request.SHA256)
}

func writeUpdateRequest(state *os.Root, r updateRequest) error {
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	temp := ".update-" + rand.Text() + ".tmp"
	file, err := state.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = state.Rename(temp, updateRequestName)
	}
	if err != nil {
		_ = state.Remove(temp)
	}
	return err
}

func readUpdateRequest(state *os.Root) (updateRequest, bool, error) {
	link, err := state.Lstat(updateRequestName)
	if errors.Is(err, fs.ErrNotExist) {
		return updateRequest{}, false, nil
	}
	if err != nil || !link.Mode().IsRegular() {
		return updateRequest{}, true, errors.New("the update request is not a regular file")
	}
	file, err := state.OpenFile(updateRequestName, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return updateRequest{}, true, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() > updateRequestMax || !ownedByThisUser(info) {
		return updateRequest{}, true, errors.New("the update request is not a small file of this account")
	}
	data, err := io.ReadAll(io.LimitReader(file, updateRequestMax+1))
	if err != nil {
		return updateRequest{}, true, err
	}
	r, err := decodeUpdateRequest(data)
	return r, true, err
}

func (h userServiceHost) installedCopyRuns() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	running, err := filepath.EvalSymlinks(exe)
	if err != nil {
		return false
	}
	installed, err := filepath.EvalSymlinks(h.programPath())
	return err == nil && running == installed
}

func productionNodeUpdater(state *NodeState, report func(string), quiesce func() (func(), bool)) *nodeUpdater {
	h, err := productionUserServiceHost(io.Discard)
	if err != nil {
		report("updates are off: " + err.Error())
		return nil
	}
	return &nodeUpdater{
		request: func() (updateRequest, bool, error) { return readUpdateRequest(state.Root) },
		clear:   func() { _ = state.Root.Remove(updateRequestName) },
		program: func() (*os.Root, error) { return h.openSteps(h.backend.programSteps(), false) },
		source:  update.NewSource,
		mode: func() string {
			settings, err := LoadNodeSettings(state.Root)
			if err != nil || settings.Updates == "" {
				return UpdateAuto
			}
			return settings.Updates
		},
		running: NodeVersion,
		quiesce: quiesce,
		lock: func() (func(), error) {
			dir, err := state.Root.Open(".")
			if err != nil {
				return nil, err
			}
			release, err := lockNamed(dir, installLockName, errors.New("another install, update or uninstall is running"))
			if err != nil {
				_ = dir.Close()
				return nil, err
			}
			return func() {
				release()
				_ = dir.Close()
			}, nil
		},
		inCopy:   h.installedCopyRuns,
		report:   report,
		poll:     updatePoll,
		every:    updateEvery,
		first:    jitterWithin(updateFirstWithin),
		idleWait: updateIdleWait,
	}
}

type userUpdateHost struct {
	userServiceHost
	running   string
	source    func() (update.Source, error)
	confirm   func(question string) bool
	step      func(string) error
	installed func() (string, error)
}

func updateUserOn(ctx context.Context, h userUpdateHost, checkOnly bool) error {
	if h.euid() == 0 {
		return errUserRoot
	}
	if err := refuseProtectedInstall(h.marker); err != nil {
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
	state, err := h.openState()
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
	bin, err := h.openSteps(h.backend.programSteps(), false)
	if errors.Is(err, fs.ErrNotExist) {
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
	releaseServe, err := lockServe(dir)
	if errors.Is(err, errServeRunning) {
		if err := writeUpdateRequest(state.Root, newUpdateRequest(rel.Version, staged)); err != nil {
			return err
		}
		_, err = fmt.Fprintf(h.out, "Asked the running node to install %s when no turn is running (at most 6 hours). It restarts itself.\n", rel.Version)
		return err
	}
	if err != nil {
		return err
	}
	defer releaseServe()
	if err := swapUnix(bin, h.step, staged.SHA256); err != nil {
		return err
	}
	_, err = fmt.Fprintf(h.out, "Updated to %s. The previous program is kept as %s. No node was running: start it again to use the new program.\n", rel.Version, update.PreviousName)
	return err
}

func UpdateUserNode(running string, checkOnly bool, in io.Reader, out io.Writer) error {
	h, err := productionUserServiceHost(out)
	if err != nil {
		return err
	}
	reader := bufio.NewReader(in)
	return updateUserOn(context.Background(), userUpdateHost{
		userServiceHost: h,
		installed:       func() (string, error) { return programVersion(h.programPath()) },
		running:         running,
		source:          update.NewSource,
		confirm: func(question string) bool {
			_, _ = fmt.Fprintf(out, "%s [y/N] ", question)
			line, _ := reader.ReadString('\n')
			answer := strings.ToLower(strings.TrimSpace(line))
			return answer == "y" || answer == "yes"
		},
	}, checkOnly)
}
