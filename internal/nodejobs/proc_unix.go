//go:build unix

package nodejobs

import (
	"io"
	"os"
	"os/exec"
	"syscall"
	"time"
)

const gateScript = `read -r _ <&3 || exit 125; exec 3<&-; exec /bin/sh -c "$0"`

const sweepPasses = 8

type group struct {
	cmd    *exec.Cmd
	id     string
	cgroup string
	seen   map[int]string
}

type entry struct {
	pid, ppid, pgid int
	zombie          bool
	start           string
}

func startCommand(spec Spec, out io.Writer, ready func(Mark) error) (process, error) {
	gate, open, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command("/bin/sh", "-c", gateScript, spec.Command)
	cmd.Dir = spec.Dir
	cmd.Env = spec.Env
	cmd.Stdout, cmd.Stderr = out, out
	cmd.ExtraFiles = []*os.File{gate}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = 2 * time.Second
	err = cmd.Start()
	_ = gate.Close()
	if err != nil {
		_ = open.Close()
		return nil, err
	}
	g := &group{cmd: cmd, id: spec.ID, cgroup: ownCgroup(spec.ID), seen: map[int]string{}}
	pid := cmd.Process.Pid
	if err := ready(Mark{Group: pid, Start: processStart(pid)}); err != nil {
		_ = open.Close()
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		_ = cmd.Wait()
		return nil, err
	}
	_, err = open.Write([]byte("\n"))
	_ = open.Close()
	if err != nil {
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		_ = cmd.Wait()
		return nil, err
	}
	return g, nil
}

func (g *group) Wait() (int, bool) {
	_ = g.cmd.Wait()
	if g.cmd.ProcessState == nil {
		return 0, false
	}
	code := g.cmd.ProcessState.ExitCode()
	return code, code >= 0
}

func (g *group) Terminate() {
	g.collect(currentEntries())
	_ = syscall.Kill(-g.cmd.Process.Pid, syscall.SIGTERM)
}

func (g *group) Kill() { g.sweep() }

func (g *group) Cleanup() { g.sweep() }

func (g *group) sweep() {
	pid := g.cmd.Process.Pid
	for range sweepPasses {
		targets := g.collect(currentEntries())
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		for _, target := range targets {
			_ = syscall.Kill(target, syscall.SIGKILL)
		}
		if len(targets) == 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	killCgroup(cgroupRoot, g.id, g.cgroup, os.Getpid())
}

func (g *group) collect(now []entry) []int {
	return collectTree(g.cmd.Process.Pid, now, g.seen)
}

func collectTree(root int, now []entry, seen map[int]string) []int {
	children := map[int][]int{}
	starts := map[int]string{}
	for _, e := range now {
		if e.zombie {
			continue
		}
		children[e.ppid] = append(children[e.ppid], e.pid)
		starts[e.pid] = e.start
	}
	found := map[int]bool{}
	queue := []int{root}
	for _, e := range now {
		if !e.zombie && e.pgid == root && e.pid != root && e.pid > 1 {
			found[e.pid] = true
			queue = append(queue, e.pid)
		}
	}
	for len(queue) > 0 {
		next := queue[0]
		queue = queue[1:]
		for _, child := range children[next] {
			if child > 1 && !found[child] {
				found[child] = true
				queue = append(queue, child)
			}
		}
	}
	for pid, start := range seen {
		if current := starts[pid]; current != "" && current == start && pid > 1 {
			found[pid] = true
		}
	}
	var targets []int
	for pid := range found {
		if pid != root && pid != os.Getpid() {
			seen[pid] = starts[pid]
			targets = append(targets, pid)
		}
	}
	return targets
}

func processStart(pid int) string {
	for _, e := range currentEntries() {
		if e.pid == pid {
			return e.start
		}
	}
	return ""
}

func ownsGroup(now []entry, state State) bool {
	members := false
	for _, e := range now {
		switch {
		case e.pid == state.Group:
			return e.start == state.GroupStart
		case e.pgid == state.Group && !e.zombie:
			members = true
		}
	}
	return members
}

func reap(id string, state State) {
	if state.Group > 1 && state.GroupStart != "" {
		now := currentEntries()
		if ownsGroup(now, state) {
			seen := map[int]string{}
			for range sweepPasses {
				targets := collectTree(state.Group, now, seen)
				_ = syscall.Kill(-state.Group, syscall.SIGKILL)
				for _, target := range targets {
					_ = syscall.Kill(target, syscall.SIGKILL)
				}
				if len(targets) == 0 {
					break
				}
				time.Sleep(20 * time.Millisecond)
				now = currentEntries()
			}
		}
	}
	killCgroup(cgroupRoot, id, state.Cgroup, 0)
}
