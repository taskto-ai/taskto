package browser

import (
	"errors"
	"os/exec"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestAMacGroupOfOnlyDeadProcessesIsEnding(t *testing.T) {
	cmd := exec.Command("/bin/sleep", "300")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	pgid := cmd.Process.Pid
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	if got := groupStateOf(pgid); got != groupLive {
		t.Fatalf("a running group: state %d", got)
	}
	if members, err := listGroupMembers(pgid); err != nil || len(members) != 1 || members[0] != (groupMember{uid: processUID()}) {
		t.Fatalf("a running group's members: %+v %v", members, err)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for groupStateOf(pgid) != groupEnding {
		if time.Now().After(deadline) {
			members, err := listGroupMembers(pgid)
			t.Fatalf("a killed process nobody waited for: state %d, %+v %v, signal 0: %v", groupStateOf(pgid), members, err, signalGroup(pgid, 0))
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !waitGroupEnded(pgid, 0) {
		t.Error("a group of only dead processes is waited for")
	}
	_ = cmd.Wait()
	if got := groupStateOf(pgid); got != groupGone {
		t.Errorf("after the wait: state %d", got)
	}
}

func TestAMacGroupOfAnotherUsersLiveProcessIsUnknown(t *testing.T) {
	if processUID() == 0 {
		t.Skip("root may signal every process")
	}
	all, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range all {
		pid := int(p.Proc.P_pid)
		if pid <= 1 || pid != int(p.Eproc.Pgid) || p.Eproc.Pcred.P_ruid != 0 {
			continue
		}
		if p.Proc.P_stat == statZombie || p.Proc.P_flag&flagExiting != 0 || !errors.Is(signalGroup(pid, 0), syscall.EPERM) {
			continue
		}
		if got := groupStateOf(pid); got == groupUnknown {
			return
		}
		t.Errorf("a live group of root's: state %d", groupStateOf(pid))
	}
	t.Fatal("no live group of root's was read as unknown")
}
