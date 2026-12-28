package nodes

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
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
	launch func(path string) error
	admin  func() bool
	out    func(string)
	step   func(string) error
}

func productionInstaller(state *NodeState, out func(string)) userInstaller {
	host := productionUserHost(state)
	return userInstaller{
		userHost: host,
		keeper:   productionKeeperHost(state),
		entry:    productionRunEntry(),
		source:   installSource,
		launch:   func(path string) error { return launchProgram(path, state.owner, "") },
		admin:    func() bool { return memberOfAdministrators(windows.GetCurrentProcessToken()) },
		out:      out,
	}
}

func (i userInstaller) binDir() string { return i.state.binDir() }

func (i userInstaller) launcherPath() string { return i.state.launcherPath() }

func (s *NodeState) launcherPath() string { return filepath.Join(s.binDir(), userLauncherName) }

func (s *NodeState) launcherValue() string {
	path := s.launcherPath()
	if known, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0); err == nil && strings.EqualFold(known, s.root) {
		path = localAppDataVar + path[len(s.root):]
	}
	return `"` + path + `" ` + keeperArgument
}

func (i userInstaller) value() string { return i.state.launcherValue() }

func installSource() (string, string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", "", err
	}
	dir := filepath.Dir(exe)
	return exe, filepath.Join(dir, userKeeperName), nil
}

func launchProgram(path string, owner *windows.SID, want string) error {
	start := func(flags uint32) error {
		cmd := exec.CommandContext(context.Background(), path, keeperArgument)
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: flags}
		if err := checkedStart(path, owner, want, cmd.Start); err != nil {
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
	return installUserEntry(AdmitUser, OpenNodeState, func(state *NodeState) error {
		return productionInstaller(state, out).install()
	})
}

func installUserEntry(admit func() error, open func() (*NodeState, error), install func(*NodeState) error) error {
	if err := admit(); err != nil {
		return err
	}
	state, err := open()
	if err != nil {
		return err
	}
	defer func() { _ = state.Close() }()
	return install(state)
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
	err = i.register(program, keeper)
	unlockUpdate()
	release()
	if err != nil {
		return err
	}
	if err := i.launch(i.launcherPath()); err != nil {
		return err
	}
	i.out("The node is installed and starts when you sign in. Pair it with: taskto node pair --server <url>")
	return nil
}

func (i userInstaller) mark(name string) error {
	if i.step == nil {
		return nil
	}
	return i.step(name)
}

func (i userInstaller) register(program, keeper string) error {
	id, err := i.copyPrograms(program, keeper)
	if err != nil {
		return err
	}
	if err := i.mark("published"); err != nil {
		return err
	}
	if err := i.entry.set(i.state.launcherValue()); err != nil {
		return err
	}
	if err := i.mark("registered"); err != nil {
		return err
	}
	i.state.prune(id)
	return nil
}

func hashFile(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()
	hash := sha256.New()
	if _, err := io.Copy(hash, io.LimitReader(file, update.MaxProgramBytes+1)); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

func (i userInstaller) copyPrograms(program, keeper string) (string, error) {
	programSum, err := hashFile(program)
	if err != nil {
		return "", err
	}
	keeperSum, err := hashFile(keeper)
	if err != nil {
		return "", err
	}
	id := pairID(programSum, keeperSum)
	policy := i.state.policy()
	if err := policy.EnsureDir(i.binDir()); err != nil {
		return "", err
	}
	if i.state.verifyPair(id) != nil {
		dir := i.state.pairDir(id)
		if err := i.state.removePair(id); err != nil {
			return "", err
		}
		if err := policy.EnsureDir(dir); err != nil {
			return "", err
		}
		if err := copyProgram(policy, dir, userProgramName, program); err != nil {
			return "", err
		}
		if err := copyProgram(policy, dir, userKeeperName, keeper); err != nil {
			return "", err
		}
		if err := i.state.verifyPair(id); err != nil {
			return "", err
		}
	}
	if err := i.writeLauncher(keeper, keeperSum); err != nil {
		return "", err
	}
	return id, i.state.writePointer(id)
}

func (i userInstaller) writeLauncher(keeper, keeperSum string) error {
	policy := i.state.policy()
	if sum, err := hashProgram(i.state.launcherPath(), i.state.owner); err == nil && sum == keeperSum {
		return nil
	}
	return copyProgram(policy, i.binDir(), userLauncherName, keeper)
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

func (i userInstaller) stopNode() (func(), error) {
	releaseKeeper, err := lockKeeper(i.keeper)
	if err != nil {
		return nil, err
	}
	within := i.keeper.wait
	if within <= 0 {
		within = keeperStopWait
	}
	serve, err := waitKeeperLock(i.state.policy(), i.state.Path, serveLockName, within)
	if err != nil {
		releaseKeeper()
		if errors.Is(err, errKeeperStillRunning) {
			return nil, errNodeStillRunning
		}
		return nil, err
	}
	unlockUpdate, err := i.state.lockUpdate()
	if err != nil {
		_ = serve.Close()
		releaseKeeper()
		return nil, err
	}
	return func() {
		unlockUpdate()
		_ = serve.Close()
		releaseKeeper()
	}, nil
}

func (i userInstaller) uninstall(forget bool) error {
	release, err := i.stopNode()
	if err != nil {
		return err
	}
	defer release()
	if err := i.entry.remove(); err != nil {
		return err
	}
	if err := i.removeCredential(); err != nil {
		return err
	}
	if err := clearPairedSwitches(i.state); err != nil {
		i.out("Terminals and the model could not be switched off; the next pairing switches them off: " + err.Error())
	}
	if err := i.removePrograms(func(string) bool { return true }); err != nil {
		return err
	}
	if forget {
		if err := i.forgetFiles(); err != nil {
			return err
		}
	}
	i.out(uninstallNote(forget))
	return nil
}

func uninstallNote(forget bool) string {
	if forget {
		return "The node is uninstalled and its credential, files and CLI sign-ins are removed. Remove the computer in Settings too if it is still listed."
	}
	return "The node is uninstalled and its credential is removed. The CLI sign-ins and working folders were left: run taskto node uninstall --forget to remove them. Remove the computer in Settings too if it is still listed."
}

func (i userInstaller) removePrograms(ours func(name string) bool) error {
	entries, err := os.ReadDir(i.binDir())
	if notThere(err) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !ours(entry.Name()) {
			continue
		}
		if err := i.state.removePair(entry.Name()); err != nil {
			if i.isRunningFromBin() {
				i.out("Remove " + filepath.Join(i.binDir(), entry.Name()) + " by hand: this command is running from it.")
				continue
			}
			return err
		}
	}
	return nil
}

func (i userInstaller) isRunningFromBin() bool {
	exe, err := os.Executable()
	return err == nil && strings.HasPrefix(strings.ToLower(exe), strings.ToLower(i.binDir())+`\`)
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
		if err := i.state.removeTree(filepath.Join(i.state.Path, entry.Name()), entry); err != nil {
			return err
		}
	}
	return nil
}

type doctorLine struct {
	code string
	run  func() (checked bool, err error)
}

func found(look func() error) func() (bool, error) {
	return func() (bool, error) { return look() == nil, nil }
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
		{"terminal", func() (bool, error) { return NodeTerminalsOn(i.state) }},
		{"model", func() (bool, error) {
			_, on, err := NodeModel(i.state)
			return on, err
		}},
		{"chrome", found(i.chromeFound)},
		{"desktop", found(WindowsDisplayFound)},
		{"git", found(GitForWindows)},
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
	if i.notInstalled() {
		return false, nil
	}
	id, err := i.state.readPointer()
	if err != nil {
		return true, err
	}
	if err := i.state.verifyPair(id); err != nil {
		return true, err
	}
	_, err = hashProgram(i.launcherPath(), i.state.owner)
	return true, err
}

func (i userInstaller) checkService() (bool, error) {
	if i.notInstalled() {
		return false, nil
	}
	value, err := i.entry.get()
	if err != nil || value != i.value() {
		return true, errInstallEntry
	}
	running, err := keeperRunning(i.keeper)
	if err != nil {
		return true, err
	}
	if !running {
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
