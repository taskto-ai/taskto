//go:build linux || darwin

package shellterm

import (
	"cmp"
	"errors"
	"os"
	"slices"
	"syscall"
	"time"
)

const (
	hangupGrace = time.Second
	killWait    = 3 * time.Second
	sweepPause  = 10 * time.Millisecond
	emptyLooks  = 2
)

var errSurvivors = errors.New("some of the terminal's programs could not be ended")

type entry struct {
	pid, ppid, sid int
	zombie         bool
	start          string
}

type tree struct {
	shell int
	start string
	root  int
	seen  map[int]string
}

func newTree(shell int, start string, root int) *tree {
	return &tree{shell: shell, start: start, root: root, seen: map[int]string{}}
}

func (t *tree) members(now []entry) []int {
	children := map[int][]int{}
	starts := map[int]string{}
	parents := map[int]int{}
	for _, e := range now {
		children[e.ppid] = append(children[e.ppid], e.pid)
		starts[e.pid] = e.start
		parents[e.pid] = e.ppid
	}
	leader, taken := starts[t.shell]
	ours := t.shell > 1 && (!taken || leader == t.start)
	found := map[int]bool{}
	var queue []int
	add := func(pid int) {
		if pid > 1 && pid != t.root && pid != os.Getpid() && !found[pid] {
			found[pid] = true
			queue = append(queue, pid)
		}
	}
	if t.root > 1 {
		queue = append(queue, t.root)
	}
	for _, e := range now {
		if ours && e.sid == t.shell {
			add(e.pid)
		}
		if start, known := t.seen[e.pid]; known && start == e.start {
			add(e.pid)
		}
	}
	for len(queue) > 0 {
		next := queue[0]
		queue = queue[1:]
		for _, child := range children[next] {
			add(child)
		}
	}
	var members []int
	for _, e := range now {
		if found[e.pid] && !e.zombie {
			t.seen[e.pid] = e.start
			members = append(members, e.pid)
		}
	}
	slices.SortStableFunc(members, func(a, b int) int {
		return cmp.Compare(ancestors(a, parents, found), ancestors(b, parents, found))
	})
	return members
}

func ancestors(pid int, parents map[int]int, found map[int]bool) int {
	n := 0
	for up := parents[pid]; found[up] && n < len(found); up = parents[up] {
		n++
	}
	return n
}

func (t *tree) signal(signals ...syscall.Signal) (int, error) {
	now, err := processes()
	if err != nil {
		return 0, err
	}
	members := t.members(now)
	for _, pid := range members {
		for _, sig := range signals {
			_ = syscall.Kill(pid, sig)
		}
	}
	return len(members), nil
}

func (t *tree) hangUp() {
	n, err := t.signal(syscall.SIGHUP, syscall.SIGCONT)
	for end := time.Now().Add(hangupGrace); err == nil && n > 0 && time.Now().Before(end); {
		time.Sleep(sweepPause)
		n, err = t.signal()
	}
}

func (t *tree) kill() error {
	empty := 0
	for end := time.Now().Add(killWait); time.Now().Before(end); time.Sleep(sweepPause) {
		n, err := t.signal(syscall.SIGKILL)
		if err != nil {
			return err
		}
		if n > 0 {
			empty = 0
			continue
		}
		if empty++; empty == emptyLooks {
			return nil
		}
	}
	return errSurvivors
}

func startOf(pid int) string {
	now, err := processes()
	if err != nil {
		return ""
	}
	for _, e := range now {
		if e.pid == pid {
			return e.start
		}
	}
	return ""
}
