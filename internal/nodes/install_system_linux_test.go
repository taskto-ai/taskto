package nodes

import (
	"crypto/sha256"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

func requireDisposableInstallHost(t *testing.T) {
	t.Helper()
	if os.Getenv("TASKTO_NODE_INSTALL_TEST") != "1" || os.Getuid() != 0 {
		t.Skip("requires a disposable privileged Linux container")
	}
}

func fakeSystemctlHost(calls *[]string) nodeHost {
	host := productionNodeHost()
	host.terminal = func() bool { return true }
	host.systemd = func() bool { return true }
	run := host.tool
	host.tool = func(name string, args ...string) error {
		if name == "systemctl" {
			*calls = append(*calls, strings.Join(args, " "))
			return nil
		}
		return run(name, args...)
	}
	return host
}

func fileHash(t *testing.T, path string) [32]byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return sha256.Sum256(data)
}

func TestInstallAndUninstallOnARealLinuxHost(t *testing.T) {
	requireDisposableInstallHost(t)
	if out, err := exec.Command("useradd", "-m", "-s", "/bin/sh", "person").CombinedOutput(); err != nil {
		t.Fatalf("useradd: %v %s", err, out)
	}
	t.Setenv("SUDO_USER", "person")
	var calls []string
	host := fakeSystemctlHost(&calls)
	if err := installOn(host, ""); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(GateStatePath, gateCredentialName), []byte("kept"), 0600); err != nil {
		t.Fatal(err)
	}
	unlock, err := lockInstall()
	if err != nil {
		t.Fatal(err)
	}
	if err := installOn(host, ""); err == nil {
		t.Fatal("installed while another install held the lock")
	}
	unlock()
	if err := installOn(host, ""); err != nil {
		t.Fatalf("a second install: %v", err)
	}
	if data, err := os.ReadFile(filepath.Join(GateStatePath, gateCredentialName)); err != nil || string(data) != "kept" {
		t.Fatalf("an upgrade lost the credential: %q %v", data, err)
	}
	if err := os.Remove(filepath.Join(GateStatePath, gateCredentialName)); err != nil {
		t.Fatal(err)
	}
	accounts, err := readInstallerAccounts("/etc/passwd")
	if err != nil {
		t.Fatal(err)
	}
	gate, person := accounts[installerGateAccount], accounts["person"]
	if gate.uid == 0 || gate.uid == person.uid {
		t.Fatalf("accounts %v", accounts)
	}
	var st unix.Stat_t
	if err := unix.Stat(GateStatePath, &st); err != nil || st.Uid != gate.uid || st.Mode&07777 != 0700 {
		t.Fatalf("gate state: %v %o %d", err, st.Mode, st.Uid)
	}
	if err := unix.Stat(nodeExecutable, &st); err != nil || st.Uid != 0 || st.Mode&07777 != 0755 {
		t.Fatalf("copy: %v %o", err, st.Mode)
	}
	self, _ := os.Executable()
	if fileHash(t, self) != fileHash(t, nodeExecutable) {
		t.Fatal("the copy is not the running program")
	}
	unit, err := os.ReadFile(filepath.Join(nodeUnitDir, nodeUnitName))
	if err != nil || string(unit) != nodeUnit {
		t.Fatalf("unit %q %v", unit, err)
	}
	metadata, err := readSupervisorMetadataAt(supervisorMetadataPath)
	if err != nil || metadata.NodeUID != person.uid || metadata.GateUID != gate.uid || metadata.NodeHome != person.home {
		t.Fatalf("metadata %+v %v", metadata, err)
	}
	if got := strings.Join(calls, "|"); !strings.HasSuffix(got, "daemon-reload|enable "+nodeUnitName+"|restart "+nodeUnitName) {
		t.Fatalf("systemctl %s", got)
	}

	marker := filepath.Join(person.home, "marker")
	if err := os.WriteFile(marker, []byte("visible"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(marker, int(person.uid), int(person.gid)); err != nil {
		t.Fatal(err)
	}
	read := exec.Command("/bin/cat", marker)
	read.Env = []string{"PATH=/usr/bin:/bin"}
	read.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: person.uid, Gid: person.gid, Groups: []uint32{}}}
	if got, err := read.Output(); err != nil || string(got) != "visible" {
		t.Fatalf("the person's own process cannot read their home: %q %v", got, err)
	}

	if err := os.WriteFile(filepath.Join(GateStatePath, gateCredentialName), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	calls = nil
	if err := uninstallOn(host); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{GateStatePath, nodeExecutable, filepath.Join(nodeUnitDir, nodeUnitName), supervisorMetadataPath, pairControlDir} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Errorf("%s is still there: %v", path, err)
		}
	}
	if accounts, err := readInstallerAccounts("/etc/passwd"); err != nil || accounts[installerGateAccount].uid != 0 {
		t.Fatalf("the gate account is still there: %v", err)
	}
	if got := strings.Join(calls, "|"); got != "disable --now "+nodeUnitName+"|daemon-reload" {
		t.Fatalf("systemctl %s", got)
	}
	if err := uninstallOn(host); err != nil {
		t.Fatalf("a second uninstall: %v", err)
	}
}

func TestAnInstallRefusedByThePolicyChangesNothingOnARealHost(t *testing.T) {
	requireDisposableInstallHost(t)
	var calls []string
	host := fakeSystemctlHost(&calls)
	host.policy = func() error { return ErrHandoffPolicy }
	t.Setenv("SUDO_USER", "person")
	if err := installOn(host, ""); err == nil {
		t.Fatal("installed")
	}
	for _, path := range []string{GateStatePath, nodeExecutable, filepath.Join(nodeUnitDir, nodeUnitName), supervisorMetadataPath} {
		if _, err := os.Lstat(path); !os.IsNotExist(err) {
			t.Errorf("%s exists after a refusal: %v", path, err)
		}
	}
	if len(calls) != 0 {
		t.Fatalf("systemctl called: %v", calls)
	}
}

func TestAProcessOfTheSameUserCannotAttachToAStartingNodeUnderThePolicy(t *testing.T) {
	requireDisposableInstallHost(t)
	scope, err := os.ReadFile("/proc/sys/kernel/yama/ptrace_scope")
	if err != nil || strings.TrimSpace(string(scope)) != "1" {
		t.Skipf("the positive control needs Yama ptrace_scope 1, which this kernel does not have (%v)", err)
	}
	const uid = 4343
	target := exec.Command("/bin/sleep", "30")
	target.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uid, Gid: uid, Groups: []uint32{}}}
	if err := target.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = target.Process.Kill(); _ = target.Wait() }()
	self, _ := os.Executable()
	shared, err := os.MkdirTemp("", "taskto-attach-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(shared) })
	if err := os.Chmod(shared, 0755); err != nil {
		t.Fatal(err)
	}
	binary := filepath.Join(shared, "nodes.test")
	data, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(binary, data, 0755); err != nil {
		t.Fatal(err)
	}
	attach := func(pid int, own bool) error {
		cmd := exec.Command(binary, "-test.run=^TestAttachChild$")
		cmd.Env = []string{"TASKTO_NODE_ATTACH_CHILD=1", "TASKTO_NODE_ATTACH_PID=" + strconv.Itoa(pid), "TASKTO_NODE_ATTACH_OWN=" + strconv.FormatBool(own)}
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uid, Gid: uid, Groups: []uint32{}}}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Logf("attach child: %s", out)
		}
		return err
	}
	if err := attach(0, true); err != nil {
		t.Fatalf("the control failed, so a refusal would prove nothing: %v", err)
	}
	if err := attach(target.Process.Pid, false); err != nil {
		t.Fatalf("a same-user process that is not the node's parent could attach: %v", err)
	}
}

func TestAttachChild(t *testing.T) {
	if os.Getenv("TASKTO_NODE_ATTACH_CHILD") != "1" {
		t.Skip("helper process")
	}
	runtime.LockOSThread()
	pid, _ := strconv.Atoi(os.Getenv("TASKTO_NODE_ATTACH_PID"))
	if os.Getenv("TASKTO_NODE_ATTACH_OWN") == "true" {
		own := exec.Command("/bin/sleep", "30")
		if err := own.Start(); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = own.Process.Kill(); _ = own.Wait() }()
		pid = own.Process.Pid
		if err := unix.PtraceAttach(pid); err != nil {
			t.Fatalf("attach to own child: %v", err)
		}
		var ws unix.WaitStatus
		_, _ = unix.Wait4(pid, &ws, 0, nil)
		_ = unix.PtraceDetach(pid)
		return
	}
	if err := unix.PtraceAttach(pid); err == nil {
		_ = unix.PtraceDetach(pid)
		t.Fatal("attached")
	} else if err != unix.EPERM {
		t.Fatalf("attach failed with %v, not a refusal by policy", err)
	}
}

func TestAnInstallAfterAnUninstallWorksWhenTheComputerLeavesPrivateGroupsBehind(t *testing.T) {
	requireDisposableInstallHost(t)
	login, err := os.ReadFile("/etc/login.defs")
	if err != nil {
		t.Skipf("no /etc/login.defs: %v", err)
	}
	if err := os.WriteFile("/etc/login.defs", append(login, []byte("\nUSERGROUPS_ENAB no\n")...), 0644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.WriteFile("/etc/login.defs", login, 0644) })
	if exec.Command("id", "person").Run() != nil {
		if out, err := exec.Command("useradd", "-m", "-s", "/bin/sh", "person").CombinedOutput(); err != nil {
			t.Fatalf("useradd: %v %s", err, out)
		}
	}
	t.Setenv("SUDO_USER", "person")
	var calls []string
	host := fakeSystemctlHost(&calls)
	for _, step := range []func() error{
		func() error { return installOn(host, "") },
		func() error { return uninstallOn(host) },
		func() error { return installOn(host, "") },
		func() error { return uninstallOn(host) },
	} {
		if err := step(); err != nil {
			t.Fatal(err)
		}
	}
	if groupExistsForTest(installerGateAccount) {
		t.Fatal("the private group is still there")
	}
	if made, err := readGateMarker(gateMarker); made || err != nil {
		t.Fatalf("the marker is still there: %v %v", made, err)
	}
}

func useradd(t *testing.T, args ...string) {
	t.Helper()
	if out, err := exec.Command("useradd", args...).CombinedOutput(); err != nil {
		t.Fatalf("useradd %v: %v %s", args, err, out)
	}
}

func TestUninstallOnARealHostKeepsATaskToNodeGroupTheInstallerDidNotMake(t *testing.T) {
	requireDisposableInstallHost(t)
	if out, err := exec.Command("groupadd", installerGateAccount).CombinedOutput(); err != nil {
		t.Fatalf("groupadd: %v %s", err, out)
	}
	useradd(t, "-m", "-s", "/bin/sh", "-G", installerGateAccount, "member")
	t.Cleanup(func() {
		_ = exec.Command("userdel", "member").Run()
		_ = exec.Command("groupdel", installerGateAccount).Run()
	})
	var calls []string
	if err := uninstallOn(fakeSystemctlHost(&calls)); err != nil {
		t.Fatal(err)
	}
	groups, err := exec.Command("id", "-Gn", "member").Output()
	if err != nil || !strings.Contains(string(groups), installerGateAccount) {
		t.Fatalf("the group or its member's membership was removed: %q %v", groups, err)
	}
}

func TestAReRunOfAnUninstallOnARealHostFinishesAfterAFailedGroupRemoval(t *testing.T) {
	requireDisposableInstallHost(t)
	login, err := os.ReadFile("/etc/login.defs")
	if err != nil {
		t.Skipf("no /etc/login.defs: %v", err)
	}
	if err := os.WriteFile("/etc/login.defs", append(login, []byte("\nUSERGROUPS_ENAB no\n")...), 0644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.WriteFile("/etc/login.defs", login, 0644) })
	if exec.Command("id", "person").Run() != nil {
		useradd(t, "-m", "-s", "/bin/sh", "person")
	}
	t.Setenv("SUDO_USER", "person")
	var calls []string
	host := fakeSystemctlHost(&calls)
	if err := installOn(host, ""); err != nil {
		t.Fatal(err)
	}
	if made, err := readGateMarker(gateMarker); !groupExistsForTest(installerGateAccount) || !made || err != nil {
		t.Fatalf("the install made no group or no marker: %v %v", made, err)
	}
	run := host.tool
	failGroupdel := true
	host.tool = func(name string, args ...string) error {
		if name == "groupdel" && failGroupdel {
			return errors.New("injected groupdel")
		}
		return run(name, args...)
	}
	if err := uninstallOn(host); err == nil {
		t.Fatal("a failed group removal was reported as done")
	}
	if made, err := readGateMarker(gateMarker); !made || err != nil {
		t.Fatalf("the marker went before the group: %v %v", made, err)
	}
	failGroupdel = false
	if err := uninstallOn(host); err != nil {
		t.Fatalf("the re-run: %v", err)
	}
	if groupExistsForTest(installerGateAccount) {
		t.Fatal("the re-run left the group")
	}
	if err := installOn(host, ""); err != nil {
		t.Fatalf("an install after the re-run: %v", err)
	}
}

func passwdLine(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile("/etc/passwd")
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.HasPrefix(line, installerGateAccount+":") {
			return line
		}
	}
	return ""
}

func TestAnInstallOnARealHostWithATaskToNodeAccountOrGroupIsRefusedAndTouchesNothing(t *testing.T) {
	requireDisposableInstallHost(t)
	if exec.Command("id", "person").Run() != nil {
		useradd(t, "-m", "-s", "/bin/sh", "person")
	}
	t.Setenv("SUDO_USER", "person")
	clean := func() {
		var calls []string
		_ = uninstallOn(fakeSystemctlHost(&calls))
		_ = exec.Command("userdel", installerGateAccount).Run()
		_ = exec.Command("groupdel", installerGateAccount).Run()
	}
	clean()
	for name, setup := range map[string]func(){
		"a group": func() {
			if out, err := exec.Command("groupadd", installerGateAccount).CombinedOutput(); err != nil {
				t.Fatalf("groupadd: %v %s", err, out)
			}
		},
		"an account with a login shell": func() {
			useradd(t, "-m", "-s", "/bin/sh", installerGateAccount)
		},
		"an account whose group is another one": func() {
			useradd(t, "-N", "-s", "/bin/sh", installerGateAccount)
		},
		"a dedicated looking account": func() {
			useradd(t, "--system", "--no-create-home", "--home-dir", "/nonexistent", "--shell", "/bin/false", installerGateAccount)
		},
	} {
		setup()
		before, groupBefore := passwdLine(t), groupExistsForTest(installerGateAccount)
		var calls []string
		if err := installOn(fakeSystemctlHost(&calls), ""); !errors.Is(err, errGateNamesTaken) {
			t.Errorf("%s: %v", name, err)
		}
		if passwdLine(t) != before || groupExistsForTest(installerGateAccount) != groupBefore || len(calls) != 0 {
			t.Errorf("%s: the install changed an account, a group or a service: %v", name, calls)
		}
		for _, path := range []string{GateStatePath, nodeExecutable, filepath.Join(nodeUnitDir, nodeUnitName), supervisorMetadataPath, gateMarker} {
			if _, err := os.Lstat(path); !os.IsNotExist(err) {
				t.Errorf("%s: %s exists after a refusal: %v", name, path, err)
			}
		}
		clean()
	}
}

func groupExistsForTest(name string) bool {
	return productionNodeHost().groupExists(name)
}
