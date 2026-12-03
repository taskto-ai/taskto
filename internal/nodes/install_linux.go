package nodes

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

const nodeUnit = `[Unit]
Description=taskto paired computer supervisor
After=network-online.target
Wants=network-online.target

[Service]
Type=simple
WorkingDirectory=/
ExecStart=/usr/local/libexec/taskto/taskto node supervise
Restart=always
RestartSec=5
KillMode=control-group
TimeoutStopSec=20

[Install]
WantedBy=multi-user.target
`

var (
	errInstallNeedsRoot     = errors.New("this needs root: run it with sudo")
	errInstallNeedsTerminal = errors.New("this needs a terminal")
	errInstallNeedsSystemd  = errors.New("this needs a computer that runs systemd")
	errInstallPerson        = errors.New("say which account is the person's: run it with sudo from that account, or pass --user <login>")
)

type nodeHost struct {
	root      func() bool
	terminal  func() bool
	getenv    func(string) string
	policy    func() error
	systemd   func() bool
	accounts  func() (map[string]installerAccount, error)
	tool      func(name string, args ...string) error
	setup     func(login string) error
	copySelf  func() error
	writeUnit func() error
	remove    func(what string) error

	unitPresent    func() bool
	statePresent   func() bool
	kernel         func() error
	lock           func() (func(), error)
	supervisorRuns func() bool
	groupGID       func(name string) (uint32, bool)
	readMark       func() (uint32, bool)
	writeMark      func(gid uint32) error
}

type nodeStep struct {
	name string
	run  func() error
}

func runNodeSteps(steps []nodeStep) error {
	for _, step := range steps {
		if err := step.run(); err != nil {
			return fmt.Errorf("%s: %w", step.name, err)
		}
	}
	return nil
}

func (h nodeHost) preflight() error {
	if !h.root() {
		return errInstallNeedsRoot
	}
	if !h.terminal() {
		return errInstallNeedsTerminal
	}
	return nil
}

func (h nodeHost) person(login string) (string, error) {
	if login == "" {
		login = h.getenv("SUDO_USER")
	}
	if login == "" || login == "root" || login == installerGateAccount || !validInstallerName(login) {
		return "", errInstallPerson
	}
	accounts, err := h.accounts()
	if err != nil {
		return "", err
	}
	if person, ok := accounts[login]; !ok || person.uid == 0 {
		return "", errInstallPerson
	}
	return login, nil
}

var gateShells = []string{"/bin/false", "/usr/bin/false", "/usr/sbin/nologin", "/sbin/nologin", "/usr/bin/nologin"}

var errGateAccountNotOurs = errors.New("an account named taskto-node exists but is not a dedicated account with no login shell")

func (a installerAccount) dedicatedGate() bool {
	return a.uid != 0 && a.gid != 0 && a.home == "/nonexistent" && slices.Contains(gateShells, a.shell)
}

func (h nodeHost) ensureGateAccount() error {
	accounts, err := h.accounts()
	if err != nil {
		return err
	}
	if gate, ok := accounts[installerGateAccount]; ok {
		if !gate.dedicatedGate() {
			return errGateAccountNotOurs
		}
		return nil
	}
	if h.statePresent() {
		return errors.New("gate state from an earlier installation is on this computer: run sudo taskto node uninstall first")
	}
	return h.tool("useradd", "--system", "--user-group", "--no-create-home", "--home-dir", "/nonexistent", "--shell", "/bin/false", installerGateAccount)
}

func (h nodeHost) recordGateGroup() error {
	accounts, err := h.accounts()
	if err != nil {
		return err
	}
	gate, ok := accounts[installerGateAccount]
	if gid, present := h.groupGID(installerGateAccount); ok && present && gid == gate.gid {
		return h.writeMark(gid)
	}
	return nil
}

func (h nodeHost) stopService() error {
	if !h.unitPresent() {
		return nil
	}
	return h.tool("systemctl", "disable", "--now", nodeUnitName)
}

func (h nodeHost) startService() error {
	for _, args := range [][]string{{"daemon-reload"}, {"enable", nodeUnitName}, {"restart", nodeUnitName}} {
		if err := h.tool("systemctl", args...); err != nil {
			_ = h.tool("systemctl", "disable", "--now", nodeUnitName)
			return err
		}
	}
	return nil
}

func installOn(h nodeHost, login string) error {
	if err := h.preflight(); err != nil {
		return err
	}
	if err := h.policy(); err != nil {
		return fmt.Errorf("this computer does not meet the protected handoff policy (Yama ptrace_scope of 1 or more): %w", err)
	}
	if err := h.kernel(); err != nil {
		return err
	}
	if !h.systemd() {
		return errInstallNeedsSystemd
	}
	login, err := h.person(login)
	if err != nil {
		return err
	}
	unlock, err := h.lock()
	if err != nil {
		return err
	}
	defer unlock()
	return runNodeSteps([]nodeStep{
		{"stop the running service", h.stopService},
		{"make sure no supervisor runs", h.requireNoSupervisor},
		{"create the gate account", h.ensureGateAccount},
		{"record the gate's group", h.recordGateGroup},
		{"record the accounts and prepare the gate's state", func() error { return h.setup(login) }},
		{"copy the program", h.copySelf},
		{"write the service", h.writeUnit},
		{"start the service", h.startService},
	})
}

func (h nodeHost) requireNoSupervisor() error {
	if h.supervisorRuns() {
		return errors.New("a supervisor is still running: stop it first")
	}
	return nil
}

func uninstallOn(h nodeHost) error {
	if err := h.preflight(); err != nil {
		return err
	}
	unlock, err := h.lock()
	if err != nil {
		return err
	}
	defer unlock()
	removeUnit := func() error {
		if err := h.remove("unit"); err != nil {
			return err
		}
		return h.tool("systemctl", "daemon-reload")
	}
	return runNodeSteps([]nodeStep{
		{"stop the service", h.stopService},
		{"make sure no supervisor runs", h.requireNoSupervisor},
		{"remove the service", removeUnit},
		{"remove the gate's state and credential", func() error { return h.remove("state") }},
		{"remove the recorded accounts", func() error { return h.remove("metadata") }},
		{"remove the copy of the program", func() error { return h.remove("copy") }},
		{"remove the control socket", func() error { return h.remove("control") }},
		{"remove the gate account", h.removeGateAccount},
	})
}

func (h nodeHost) removeGateAccount() error {
	accounts, err := h.accounts()
	if err != nil {
		return err
	}
	if gate, ok := accounts[installerGateAccount]; ok {
		if !gate.dedicatedGate() {
			return errGateAccountNotOurs
		}
		if err := h.tool("userdel", installerGateAccount); err != nil {
			return err
		}
	}
	if marked, ok := h.readMark(); ok {
		if gid, present := h.groupGID(installerGateAccount); present && gid == marked {
			if err := h.tool("groupdel", installerGateAccount); err != nil {
				return err
			}
		}
	}
	return h.remove("group marker")
}

func Install(login string) error { return installOn(productionNodeHost(), login) }

func Uninstall() error { return uninstallOn(productionNodeHost()) }

func productionNodeHost() nodeHost {
	return nodeHost{
		root:     func() bool { return unix.Getuid() == 0 && unix.Geteuid() == 0 },
		terminal: func() bool { return isTerminal(0) && isTerminal(1) },
		getenv:   os.Getenv,
		policy:   CheckHandoffPolicy,
		systemd: func() bool {
			var st unix.Stat_t
			return unix.Lstat("/run/systemd/system", &st) == nil && st.Mode&unix.S_IFMT == unix.S_IFDIR
		},
		accounts:       func() (map[string]installerAccount, error) { return readInstallerAccounts("/etc/passwd") },
		tool:           runSystemTool,
		setup:          SetupInstaller,
		copySelf:       copyProgram,
		writeUnit:      writeUnit,
		remove:         removeInstalled,
		unitPresent:    func() bool { return exists(filepath.Join(nodeUnitDir, nodeUnitName)) },
		statePresent:   func() bool { return exists(GateStatePath) },
		kernel:         kernelAtLeast5_11,
		lock:           lockInstall,
		supervisorRuns: supervisorAnswers,
		groupGID:       groupGID,
		readMark:       func() (uint32, bool) { return readGroupMarker(gateGroupMarker) },
		writeMark:      func(gid uint32) error { return writeGroupMarker(gateGroupMarker, gid) },
	}
}

func isTerminal(fd int) bool {
	_, err := unix.IoctlGetTermios(fd, unix.TCGETS)
	return err == nil
}

func openRunningProgram() (*os.File, error) {
	return os.Open("/proc/self/exe")
}

func copyProgram() error {
	src, err := openRunningProgram()
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	var st unix.Stat_t
	if err = unix.Fstat(int(src.Fd()), &st); err != nil || st.Mode&unix.S_IFMT != unix.S_IFREG {
		return errors.New("the running program is not a regular file")
	}
	if err = ensureRootDirectory(nodeCopyDir); err != nil {
		return err
	}
	return installRootFile(nodeCopyDir, filepath.Base(nodeExecutable), 0755, src)
}

func writeUnit() error {
	if err := ensureRootDirectory(nodeUnitDir); err != nil {
		return err
	}
	return installRootFile(nodeUnitDir, nodeUnitName, 0644, strings.NewReader(nodeUnit))
}

func removeInstalled(what string) error {
	switch what {
	case "unit":
		_, err := removeRootFile(nodeUnitDir, nodeUnitName)
		return err
	case "state":
		return removeTree(GateStatePath)
	case "metadata":
		dir := filepath.Dir(supervisorMetadataPath)
		if _, err := removeRootFile(dir, filepath.Base(supervisorMetadataPath)); err != nil {
			return err
		}
		_ = unix.Rmdir(dir)
		_ = unix.Rmdir(filepath.Dir(dir))
		return nil
	case "copy":
		if _, err := removeRootFile(nodeCopyDir, filepath.Base(nodeExecutable)); err != nil {
			return err
		}
		_ = unix.Rmdir(nodeCopyDir)
		return nil
	case "control":
		return removeTree(pairControlDir)
	case "group marker":
		_, err := removeRootFile(filepath.Dir(gateGroupMarker), filepath.Base(gateGroupMarker))
		return err
	}
	return errors.New("unknown removal")
}

func runSystemTool(name string, args ...string) error {
	var path string
	for _, dir := range []string{"/usr/sbin", "/usr/bin", "/sbin", "/bin"} {
		var st unix.Stat_t
		if unix.Lstat(filepath.Join(dir, name), &st) == nil && st.Mode&unix.S_IFMT == unix.S_IFREG {
			path = filepath.Join(dir, name)
			break
		}
	}
	if path == "" {
		return fmt.Errorf("%s is not installed", name)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = []string{"PATH=/usr/sbin:/usr/bin:/sbin:/bin", "LANG=C"}
	out, err := cmd.CombinedOutput()
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s failed: %w: %.200s", name, err, strings.TrimSpace(string(out)))
}

func exists(path string) bool {
	var st unix.Stat_t
	return unix.Lstat(path, &st) == nil
}

func kernelAtLeast5_11() error {
	var u unix.Utsname
	if err := unix.Uname(&u); err != nil {
		return err
	}
	return checkKernelRelease(unix.ByteSliceToString(u.Release[:]))
}

func checkKernelRelease(release string) error {
	var major, minor int
	if _, err := fmt.Sscanf(release, "%d.%d", &major, &minor); err != nil || major < 5 || (major == 5 && minor < 11) {
		return errors.New("this needs Linux 5.11 or later")
	}
	return nil
}

func lockInstall() (func(), error) {
	fd, err := unix.Open("/run/taskto-node-install.lock", unix.O_RDWR|unix.O_CREAT|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if err != nil {
		return nil, err
	}
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Uid != 0 || st.Mode&unix.S_IFMT != unix.S_IFREG || unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB) != nil {
		_ = unix.Close(fd)
		return nil, errors.New("another install or uninstall is running")
	}
	return func() { _ = unix.Close(fd) }, nil
}

func supervisorAnswers() bool {
	conn, err := (&net.Dialer{Timeout: 2 * time.Second}).Dial("unix", filepath.Join(pairControlDir, pairControlSocket))
	if err != nil {
		return false
	}
	_ = conn.Close()
	return true
}
