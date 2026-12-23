package shellterm

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

var cgroupRoot = "/sys/fs/cgroup"

func scopeName(id string) string { return "taskto-terminal-" + id + ".scope" }

func validCgroup(id, cgroup string) bool {
	return path.IsAbs(cgroup) && path.Clean(cgroup) == cgroup && path.Base(cgroup) == scopeName(id)
}

func ownCgroup() string {
	raw, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return ""
	}
	for line := range strings.Lines(string(raw)) {
		if cgroup, ok := strings.CutPrefix(strings.TrimRight(line, "\n"), "0::"); ok {
			return cgroup
		}
	}
	return ""
}

func killScope(id, cgroup string) error {
	if !validCgroup(id, cgroup) {
		return nil
	}
	dir := filepath.Join(cgroupRoot, filepath.FromSlash(cgroup))
	for end := time.Now().Add(killWait); time.Now().Before(end); time.Sleep(sweepPause) {
		pids := scopeMembers(dir)
		if len(pids) == 0 {
			return nil
		}
		if f, err := os.OpenFile(filepath.Join(dir, "cgroup.kill"), os.O_WRONLY, 0); err == nil {
			_, err = f.WriteString("1")
			_ = f.Close()
			if err == nil {
				continue
			}
		}
		for _, pid := range pids {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	}
	return errSurvivors
}

func scopeMembers(dir string) []int {
	var pids []int
	scope := os.DirFS(dir)
	_ = fs.WalkDir(scope, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.Name() != "cgroup.procs" {
			return nil
		}
		raw, _ := fs.ReadFile(scope, name)
		for _, field := range strings.Fields(string(raw)) {
			if pid, err := strconv.Atoi(field); err == nil && pid > 1 && pid != os.Getpid() {
				pids = append(pids, pid)
			}
		}
		return nil
	})
	return pids
}
