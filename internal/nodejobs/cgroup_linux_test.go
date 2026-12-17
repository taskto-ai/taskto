package nodejobs

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"syscall"
	"testing"
)

func fakeCgroup(t *testing.T, leaf string, pids ...int) (root string) {
	t.Helper()
	root = t.TempDir()
	dir := filepath.Join(root, "user.slice", leaf)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	var list string
	for _, pid := range pids {
		list += strconv.Itoa(pid) + "\n"
	}
	if err := os.WriteFile(filepath.Join(dir, "cgroup.procs"), []byte(list), 0o600); err != nil {
		t.Fatal(err)
	}
	return root
}

func sleeperIn(t *testing.T) *exec.Cmd {
	t.Helper()
	exe, _ := os.Executable()
	cmd := exec.Command(exe, "sleeper", filepath.Join(t.TempDir(), "pid"))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return cmd
}

func reaped(cmd *exec.Cmd) bool {
	var status syscall.WaitStatus
	pid, _ := syscall.Wait4(cmd.Process.Pid, &status, syscall.WNOHANG, nil)
	return pid == cmd.Process.Pid
}

func running(cmd *exec.Cmd) bool {
	var status syscall.WaitStatus
	pid, _ := syscall.Wait4(cmd.Process.Pid, &status, syscall.WNOHANG, nil)
	return pid == 0
}

func TestTheJobsControlGroupIsKilledExceptTheSupervisor(t *testing.T) {
	id := newID()
	victim := sleeperIn(t)
	bystander := sleeperIn(t)
	root := fakeCgroup(t, scopeName(id), victim.Process.Pid, bystander.Process.Pid)
	killCgroup(root, id, "/user.slice/"+scopeName(id), bystander.Process.Pid)
	eventually(t, "the member to be killed", func() bool { return reaped(victim) })
	if !running(bystander) {
		t.Fatal("the supervisor itself was killed")
	}
}

func TestAControlGroupThatIsNotTheJobsScopeIsLeftAlone(t *testing.T) {
	id := newID()
	victim := sleeperIn(t)
	for _, leaf := range []string{"app.slice", scopeName(newID()), "taskto-job-" + id + ".service"} {
		root := fakeCgroup(t, leaf, victim.Process.Pid)
		killCgroup(root, id, "/user.slice/"+leaf, 0)
	}
	for _, cgroup := range []string{"", "user.slice/" + scopeName(id), "/user.slice/../user.slice/" + scopeName(id), "/user.slice//" + scopeName(id)} {
		killCgroup(fakeCgroup(t, scopeName(id), victim.Process.Pid), id, cgroup, 0)
	}
	if !running(victim) {
		t.Fatal("a process outside the job's scope was killed")
	}
}
