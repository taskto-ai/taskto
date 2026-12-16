//go:build darwin

package cliworker

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"syscall"
	"testing"
	"time"
)

type watchedGroup struct {
	cmd    *exec.Cmd
	exited chan struct{}
	status syscall.WaitStatus
}

func startParent(t *testing.T) *exec.Cmd {
	t.Helper()
	cmd := exec.Command("/bin/sleep", "300")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	return cmd
}

func startGroup(t *testing.T, script string) *watchedGroup {
	t.Helper()
	cmd := exec.Command("/bin/sh", "-c", script)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	g := &watchedGroup{cmd: cmd, exited: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		g.status = cmd.ProcessState.Sys().(syscall.WaitStatus)
		close(g.exited)
	}()
	t.Cleanup(func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-g.exited
	})
	return g
}

func (g *watchedGroup) endsWithin(t *testing.T, limit time.Duration) bool {
	t.Helper()
	select {
	case <-g.exited:
		return true
	case <-time.After(limit):
		return false
	}
}

func (g *watchedGroup) killedBySignal() bool {
	return g.status.Signaled() && g.status.Signal() == syscall.SIGKILL
}

func killAndReap(t *testing.T, cmd *exec.Cmd) {
	t.Helper()
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
}

func recordEnds() (func(int), func() []int) {
	var mu sync.Mutex
	var ended []int
	return func(pgid int) {
			mu.Lock()
			ended = append(ended, pgid)
			mu.Unlock()
		}, func() []int {
			mu.Lock()
			defer mu.Unlock()
			return append([]int(nil), ended...)
		}
}

func TestAGroupIsEndedWhenItsWatchedParentDies(t *testing.T) {
	parent := startParent(t)
	group := startGroup(t, "sleep 300 & wait")
	start, err := startTime(parent.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- watchGroup(parent.Process.Pid, start, group.cmd.Process.Pid, startOf(group.cmd.Process.Pid), nil, killGroup)
	}()
	time.Sleep(200 * time.Millisecond)
	select {
	case <-group.exited:
		t.Fatal("the group ended while its parent was alive")
	default:
	}
	_ = parent.Process.Kill()
	if !group.endsWithin(t, 5*time.Second) || !group.killedBySignal() {
		t.Fatalf("the group was not killed after its parent died: %v", group.status)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for groupExists(group.cmd.Process.Pid) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if groupExists(group.cmd.Process.Pid) {
		t.Fatal("a member of the group outlived the parent")
	}
}

func TestAParentThatDiedBeforeTheWatchBeganEndsTheGroupAtOnce(t *testing.T) {
	parent := startParent(t)
	start, err := startTime(parent.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	killAndReap(t, parent)
	end, ended := recordEnds()
	if err := watchGroup(parent.Process.Pid, start, os.Getpid(), startOf(os.Getpid()), nil, end); err != nil {
		t.Fatal(err)
	}
	if got := ended(); len(got) != 1 || got[0] != os.Getpid() {
		t.Fatalf("ended %v", got)
	}
}

func TestAParentWhosePidWasGivenToAnotherProcessEndsTheGroup(t *testing.T) {
	parent := startParent(t)
	end, ended := recordEnds()
	if err := watchGroup(parent.Process.Pid, "1.000000", os.Getpid(), startOf(os.Getpid()), nil, end); err != nil {
		t.Fatal(err)
	}
	if len(ended()) != 1 {
		t.Fatal("a parent with another start time was trusted")
	}
}

func TestALeaderThatEndsFirstStopsTheWatchAndKillsNothing(t *testing.T) {
	parent := startParent(t)
	start, err := startTime(parent.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	group := startGroup(t, "sleep 1")
	end, ended := recordEnds()
	done := make(chan error, 1)
	go func() {
		done <- watchGroup(parent.Process.Pid, start, group.cmd.Process.Pid, startOf(group.cmd.Process.Pid), nil, end)
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the watch outlived the leader")
	}
	if len(ended()) != 0 {
		t.Fatal("a group whose leader had ended was signalled")
	}
	<-group.exited
	if err := watchGroup(parent.Process.Pid, start, group.cmd.Process.Pid, startOf(group.cmd.Process.Pid), nil, end); err != nil || len(ended()) != 0 {
		t.Fatalf("a leader that was gone before the watch began: %v %v", err, ended())
	}
}

func TestTheWatcherProcessEndsTheGroupWhenTheParentDies(t *testing.T) {
	parent := startParent(t)
	group := startGroup(t, "sleep 300 & wait")
	if err := watchParentOf(parent.Process.Pid, group.cmd.Process.Pid, group.cmd.Process.Pid, func() int { return parent.Process.Pid }); err != nil {
		t.Fatal(err)
	}
	select {
	case <-group.exited:
		t.Fatal("the group ended while its parent was alive")
	case <-time.After(300 * time.Millisecond):
	}
	_ = parent.Process.Kill()
	if !group.endsWithin(t, 5*time.Second) || !group.killedBySignal() {
		t.Fatalf("the watcher process did not end the group: %v", group.status)
	}
}

func TestTheWatcherProcessEndsWithTheLeaderAndLeavesNothingBehind(t *testing.T) {
	parent := startParent(t)
	group := startGroup(t, "sleep 1")
	if err := watchParentOf(parent.Process.Pid, group.cmd.Process.Pid, group.cmd.Process.Pid, func() int { return parent.Process.Pid }); err != nil {
		t.Fatal(err)
	}
	<-group.exited
	if group.killedBySignal() {
		t.Fatal("the leader was killed with its parent alive")
	}
	_ = parent.Process.Kill()
}

func TestAHelperWhoseParentIsAlreadyGoneStartsNoWatchAndFails(t *testing.T) {
	pid := os.Getpid()
	if err := watchParentOf(1, pid, pid, func() int { return 1 }); err == nil {
		t.Fatal("a helper reparented to launchd was watched")
	}
	parent := startParent(t)
	gone := parent.Process.Pid
	killAndReap(t, parent)
	if err := watchParentOf(gone, pid, pid, func() int { return gone }); err == nil {
		t.Fatal("a helper whose parent no longer exists was watched")
	}
}

func TestAHelperThatDoesNotLeadItsGroupRefusesToWatch(t *testing.T) {
	pid := os.Getpid()
	if err := watchParentOf(os.Getppid(), pid, pid+1, os.Getppid); err == nil {
		t.Fatal("a helper outside the leader's group was watched")
	}
}

func TestTheWatcherProcessRefusesArgumentsThatAreNotPids(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"x", "1.0", "123", "1.0"},
		{"1", "1.0", "123", "1.0"},
		{"123", "1.0", "1", "1.0"},
		{"123", "1.0", strconv.Itoa(-5), "1.0"},
	} {
		cmd := exec.Command(exe, append([]string{HelperArg, WatchArg}, args...)...)
		if err := cmd.Run(); err == nil {
			t.Fatalf("%v was accepted", args)
		}
	}
}

func TestAHelperWhoseParentChangedBeforeTheIdentityWasReadIsRefused(t *testing.T) {
	parent := startParent(t)
	pid := os.Getpid()
	reused := parent.Process.Pid
	if err := watchParentOf(reused, pid, pid, func() int { return 1 }); err == nil {
		t.Fatal("a watch was accepted on a pid that is no longer the helper's parent")
	}
}

func TestAGroupWhoseLeaderEndedIsStillEndedWhenTheParentDies(t *testing.T) {
	parent := startParent(t)
	start, err := startTime(parent.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	group := startGroup(t, "sleep 300 & exit 0")
	<-group.exited
	if !groupExists(group.cmd.Process.Pid) {
		t.Fatal("the fixture left no member in the group")
	}
	done := make(chan error, 1)
	go func() {
		done <- watchGroup(parent.Process.Pid, start, group.cmd.Process.Pid, startOf(group.cmd.Process.Pid), nil, killGroup)
	}()
	time.Sleep(400 * time.Millisecond)
	if !groupExists(group.cmd.Process.Pid) {
		t.Fatal("the group ended while its parent was alive")
	}
	_ = parent.Process.Kill()
	deadline := time.Now().Add(5 * time.Second)
	for groupExists(group.cmd.Process.Pid) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if groupExists(group.cmd.Process.Pid) {
		t.Fatal("a member of the group outlived the node after its leader had exited")
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestTheWatchEndsWhenTheLeaderAndEveryMemberAreGone(t *testing.T) {
	parent := startParent(t)
	start, err := startTime(parent.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	group := startGroup(t, "sleep 1 & exit 0")
	end, ended := recordEnds()
	done := make(chan error, 1)
	go func() {
		done <- watchGroup(parent.Process.Pid, start, group.cmd.Process.Pid, startOf(group.cmd.Process.Pid), nil, end)
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the watch outlived an empty group")
	}
	if len(ended()) != 0 {
		t.Fatal("an empty group was signalled")
	}
}

func TestAVersionProbeIsEndedWhenItsParentDies(t *testing.T) {
	dir := privateTemp(t)
	prog := shellScript(t, dir, "claude", "exec sleep 300")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, "-test.run=^TestVersionProbeParentFixture$")
	cmd.Env = append(os.Environ(), "TASKTO_PROBE_PARENT="+prog, "TASKTO_PROBE_LAYOUT="+dir)
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(out)
	var pid int
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			t.Fatalf("the fixture parent gave no pid: %v", err)
		}
		if _, err := fmt.Sscanf(line, "probe-pid %d", &pid); err == nil {
			break
		}
	}
	t.Cleanup(func() { _ = syscall.Kill(-pid, syscall.SIGKILL) })
	time.Sleep(500 * time.Millisecond)
	if !groupExists(pid) {
		t.Fatal("the probe ended while its parent was alive")
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	deadline := time.Now().Add(5 * time.Second)
	for groupExists(pid) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if groupExists(pid) {
		t.Fatal("the version probe outlived its parent")
	}
}

func TestVersionProbeParentFixture(t *testing.T) {
	prog := os.Getenv("TASKTO_PROBE_PARENT")
	if prog == "" {
		t.Skip("a fixture of another test")
	}
	layout := os.Getenv("TASKTO_PROBE_LAYOUT")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	header, err := json.Marshal(helperRequest{Op: "version", LayoutRoot: layout, CLI: Claude, Bin: prog, Path: "/usr/bin:/bin", HeldBin: true})
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(exe, HelperArg)
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	cmd.Stdin = bytes.NewReader(append(header, '\n'))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	fmt.Printf("probe-pid %d\n", cmd.Process.Pid)
	time.Sleep(time.Minute)
}

func startOf(pid int) string {
	start, err := startTime(pid)
	if err != nil {
		return ""
	}
	return start
}

func TestAGroupNumberGivenToAnotherGroupIsNeverKilled(t *testing.T) {
	parent := startParent(t)
	start, err := startTime(parent.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	stranger := startGroup(t, "sleep 300 & wait")
	end, ended := recordEnds()
	done := make(chan error, 1)
	go func() {
		done <- watchGroup(parent.Process.Pid, start, stranger.cmd.Process.Pid, "1.000000", nil, end)
	}()
	time.Sleep(200 * time.Millisecond)
	_ = parent.Process.Kill()
	_ = parent.Wait()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if got := ended(); len(got) != 0 {
		t.Fatalf("a group founded by another process than the watched leader was killed: %v", got)
	}
	if !groupExists(stranger.cmd.Process.Pid) {
		t.Fatal("the stranger's group is gone")
	}
}

func TestAGroupNumberGivenToAnotherGroupIsNeverKilledWhenTheParentWasAlreadyGone(t *testing.T) {
	parent := startParent(t)
	start, err := startTime(parent.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	killAndReap(t, parent)
	stranger := startGroup(t, "sleep 300 & wait")
	end, ended := recordEnds()
	if err := watchGroup(parent.Process.Pid, start, stranger.cmd.Process.Pid, "1.000000", nil, end); err != nil {
		t.Fatal(err)
	}
	if got := ended(); len(got) != 0 {
		t.Fatalf("a stranger's group was killed: %v", got)
	}
}
