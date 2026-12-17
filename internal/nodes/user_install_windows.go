package nodes

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"taskto.ai/taskto/internal/nodes/update"
	"taskto.ai/taskto/internal/winsec"
)

const (
	userProgramName  = "taskto.exe"
	userKeeperName   = "taskto-node.exe"
	runKeyPath       = `Software\Microsoft\Windows\CurrentVersion\Run`
	runValueName     = "taskto-node"
	keeperArgument   = "keep"
	adminWarningLine = "warning administrator: on Windows, if your account is an administrator, a command an agent runs may gain administrator rights without asking you"
	localAppDataVar  = "%LOCALAPPDATA%"

	windowsCredentialName = "credential"
	windowsStatusName     = "status.json"
	windowsPairLockName   = "pair.lock"
)

var (
	errInstallSource = errors.New("taskto.exe and taskto-node.exe must be in the same folder as the program that installs them")
	errInstallEntry  = errors.New("the startup entry is not the one this version writes")
)

type runEntry struct {
	path string
	name string
}

func productionRunEntry() runEntry { return runEntry{path: runKeyPath, name: runValueName} }

func (e runEntry) get() (string, error) {
	key, err := registry.OpenKey(registry.CURRENT_USER, e.path, registry.QUERY_VALUE)
	if err != nil {
		return "", err
	}
	defer func() { _ = key.Close() }()
	value, _, err := key.GetStringValue(e.name)
	return value, err
}

func (e runEntry) set(value string) error {
	key, _, err := registry.CreateKey(registry.CURRENT_USER, e.path, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer func() { _ = key.Close() }()
	return key.SetExpandStringValue(e.name, value)
}

func (e runEntry) remove() error {
	key, err := registry.OpenKey(registry.CURRENT_USER, e.path, registry.SET_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = key.Close() }()
	if err := key.DeleteValue(e.name); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return err
	}
	return nil
}

type userInstaller struct {
	userHost
	keeper keeperHost
	entry  runEntry
	source func() (program, keeper string, err error)
	launch func(keeper string) error
	admin  func() bool
	out    func(string)
}

func productionInstaller(state *NodeState, out func(string)) userInstaller {
	host := productionUserHost(state)
	return userInstaller{
		userHost: host,
		keeper:   productionKeeperHost(state),
		entry:    productionRunEntry(),
		source:   installSource,
		launch:   launchKeeper,
		admin:    func() bool { return memberOfAdministrators(windows.GetCurrentProcessToken()) },
		out:      out,
	}
}

func (i userInstaller) binDir() string { return filepath.Join(i.state.Path, "bin") }

func (i userInstaller) keeperPath() string { return filepath.Join(i.binDir(), userKeeperName) }

func (i userInstaller) programPath() string { return filepath.Join(i.binDir(), userProgramName) }

func (i userInstaller) value() string {
	path := i.keeperPath()
	if known, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0); err == nil && strings.EqualFold(known, i.state.root) {
		path = localAppDataVar + path[len(i.state.root):]
	}
	return `"` + path + `" ` + keeperArgument
}

func installSource() (string, string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", "", err
	}
	dir := filepath.Dir(exe)
	return exe, filepath.Join(dir, userKeeperName), nil
}

func launchKeeper(path string) error {
	start := func(flags uint32) error {
		cmd := exec.CommandContext(context.Background(), path, keeperArgument)
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: flags}
		if err := cmd.Start(); err != nil {
			return err
		}
		return cmd.Process.Release()
	}
	err := start(windows.CREATE_NO_WINDOW | windows.CREATE_BREAKAWAY_FROM_JOB)
	if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return start(windows.CREATE_NO_WINDOW)
	}
	return err
}

func copyProgram(policy winsec.Private, dir, name, from string) error {
	f, err := os.Open(from)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	return policy.WriteStream(context.Background(), dir, name, f)
}

func InstallNode(out func(string)) error {
	state, err := OpenNodeState()
	if err != nil {
		return err
	}
	defer func() { _ = state.Close() }()
	return productionInstaller(state, out).install()
}

func (i userInstaller) install() error {
	if _, err := i.admit(); err != nil {
		return err
	}
	program, keeper, err := i.source()
	if err != nil {
		return err
	}
	if info, err := os.Stat(keeper); err != nil || !info.Mode().IsRegular() {
		return errInstallSource
	}
	release, err := lockKeeper(i.keeper)
	if err != nil {
		return err
	}
	unlockUpdate, err := i.state.lockUpdate()
	if err != nil {
		release()
		return err
	}
	err = i.copyPrograms(program, keeper)
	unlockUpdate()
	release()
	if err != nil {
		return err
	}
	if err := i.entry.set(i.value()); err != nil {
		return err
	}
	if err := i.launch(i.keeperPath()); err != nil {
		return err
	}
	i.out("The node is installed and starts when you sign in. Pair it with: taskto node pair --server <url>")
	return nil
}

func (i userInstaller) copyPrograms(program, keeper string) error {
	policy := i.state.policy()
	if err := policy.EnsureDir(i.binDir()); err != nil {
		return err
	}
	if err := copyProgram(policy, i.binDir(), userProgramName, program); err != nil {
		return err
	}
	return copyProgram(policy, i.binDir(), userKeeperName, keeper)
}

func UninstallNode(forget bool, out func(string)) error {
	state, err := OpenNodeState()
	if err != nil {
		return err
	}
	defer func() { _ = state.Close() }()
	return productionInstaller(state, out).uninstall(forget)
}

var errNodeStillRunning = errors.New("a taskto node of this account is still running: stop it first")

func notThere(err error) bool {
	return errors.Is(err, windows.ERROR_PATH_NOT_FOUND) || errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, os.ErrNotExist)
}

func (i userInstaller) uninstall(forget bool) error {
	releaseKeeper, err := lockKeeper(i.keeper)
	if err != nil {
		return err
	}
	defer releaseKeeper()
	within := i.keeper.wait
	if within <= 0 {
		within = keeperStopWait
	}
	policy := i.state.policy()
	serve, err := waitKeeperLock(policy, i.state.Path, serveLockName, within)
	if err != nil {
		return errNodeStillRunning
	}
	defer func() { _ = serve.Close() }()
	unlockUpdate, err := i.state.lockUpdate()
	if err != nil {
		return err
	}
	defer unlockUpdate()
	if err := i.entry.remove(); err != nil {
		return err
	}
	if err := i.removeCredential(); err != nil {
		return err
	}
	for _, name := range []string{userKeeperName, userProgramName} {
		err := policy.Remove(i.binDir(), name)
		if err != nil && !notThere(err) {
			if i.isRunningProgram(name) {
				i.out("Remove " + name + " by hand: this command is running from it.")
				continue
			}
			return err
		}
	}
	for _, name := range updateLeftovers {
		_ = policy.Remove(i.binDir(), name)
	}
	if forget {
		if err := i.forgetFiles(); err != nil {
			return err
		}
	}
	i.out(uninstallNote(forget))
	return nil
}

var updateLeftovers = []string{
	userProgramName + update.WindowsOldSufx, userKeeperName + update.WindowsOldSufx, updateStagedName, updateKeeperStagedName,
}

func uninstallNote(forget bool) string {
	if forget {
		return "The node is uninstalled and its credential, files and CLI sign-ins are removed. Remove the computer in Settings too if it is still listed."
	}
	return "The node is uninstalled and its credential is removed. The CLI sign-ins and working folders were left: run taskto node uninstall --forget to remove them. Remove the computer in Settings too if it is still listed."
}

func (i userInstaller) isRunningProgram(name string) bool {
	exe, err := os.Executable()
	return err == nil && strings.EqualFold(exe, filepath.Join(i.binDir(), name))
}

func (i userInstaller) removeCredential() error {
	store := i.state.store()
	unlock, err := store.lock()
	if err != nil {
		return err
	}
	defer unlock()
	for _, name := range []string{windowsCredentialName, windowsStatusName} {
		if err := store.policy.Remove(store.dir, name); err != nil && !notThere(err) {
			return err
		}
	}
	return nil
}

func (i userInstaller) forgetFiles() error {
	entries, err := os.ReadDir(i.state.Path)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		switch entry.Name() {
		case serveLockName, keeperLockName, windowsPairLockName, updateLockName:
			continue
		}
		if err := i.removeTree(filepath.Join(i.state.Path, entry.Name()), entry); err != nil {
			return err
		}
	}
	return nil
}

func (i userInstaller) removeTree(path string, entry os.DirEntry) error {
	policy := i.state.policy()
	if entry.IsDir() && entry.Type()&os.ModeSymlink == 0 {
		children, err := os.ReadDir(path)
		if err != nil {
			return err
		}
		for _, child := range children {
			if err := i.removeTree(filepath.Join(path, child.Name()), child); err != nil {
				return err
			}
		}
	}
	err := policy.RemoveWork(path, entry.IsDir())
	if err != nil && !notThere(err) {
		return err
	}
	return nil
}

type doctorLine struct {
	code string
	run  func() (checked bool, err error)
}

func DoctorNode(out io.Writer) error {
	state, err := OpenNodeState()
	if err != nil {
		return err
	}
	defer func() { _ = state.Close() }()
	return productionInstaller(state, nil).doctor(out)
}

func (i userInstaller) doctor(out io.Writer) error {
	store := i.state.store()
	checks := []doctorLine{
		{"install-kind", func() (bool, error) { return true, i.protected() }},
		{"not-privileged", func() (bool, error) { return true, i.privileges() }},
		{"program", i.checkProgram},
		{"service", i.checkService},
		{"state", func() (bool, error) { return true, i.state.policy().CheckDir(i.state.Path) }},
		{"credential", func() (bool, error) {
			_, state := store.load()
			switch state {
			case recordPaired:
				return true, nil
			case recordUnpaired:
				return false, nil
			}
			return true, errDoctorCredential
		}},
		{"tunnel", func() (bool, error) { return i.checkTunnel(store) }},
		{"chrome", nil},
		{"keep-awake", nil},
		{"update", nil},
		{"server", nil},
	}
	failed := false
	for _, check := range checks {
		result := "not-checked"
		if check.run != nil {
			checked, err := check.run()
			switch {
			case err != nil:
				result, failed = "failed", true
			case checked:
				result = "ok"
			}
		}
		if _, err := fmt.Fprintln(out, result, check.code); err != nil {
			return err
		}
	}
	if i.admin() {
		if _, err := fmt.Fprintln(out, adminWarningLine); err != nil {
			return err
		}
	}
	if failed {
		return errDoctorFailed
	}
	return nil
}

var (
	errDoctorFailed     = errors.New("some paired computer checks failed")
	errDoctorCredential = errors.New("the credential is not a private file of this account")
	errDoctorTunnel     = errors.New("the tunnel is not connected")
)

func (i userInstaller) checkProgram() (bool, error) {
	for _, path := range []string{i.programPath(), i.keeperPath()} {
		if err := winsec.WithProgram(path, i.state.owner, func() error { return nil }); err != nil {
			return true, err
		}
	}
	return true, nil
}

func (i userInstaller) checkService() (bool, error) {
	value, err := i.entry.get()
	if err != nil || value != i.value() {
		return true, errInstallEntry
	}
	if !keeperRunning(i.keeper) {
		return true, errKeeperNotRunning
	}
	return true, nil
}

var errKeeperNotRunning = errors.New("the keeper is not running")

func (i userInstaller) checkTunnel(store *windowsGate) (bool, error) {
	f, err := store.policy.Open(store.dir, "status.json")
	if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) {
		return false, nil
	}
	if err != nil {
		return true, err
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, 4096))
	if err != nil {
		return true, err
	}
	var status struct {
		Tunnel TunnelCode `json:"tunnel"`
	}
	if err := json.Unmarshal(data, &status); err != nil || !slices.Contains(tunnelCodes, status.Tunnel) || status.Tunnel != TunnelConnected {
		return true, errDoctorTunnel
	}
	return true, nil
}
