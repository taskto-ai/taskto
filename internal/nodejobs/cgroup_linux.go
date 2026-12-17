package nodejobs

import (
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

var cgroupRoot = "/sys/fs/cgroup"

const cgroupPasses = 50

func validCgroup(id, cgroup string) bool {
	return ValidID(id) && cgroup != "" && path.IsAbs(cgroup) && path.Clean(cgroup) == cgroup && path.Base(cgroup) == scopeName(id)
}

func ownCgroup(id string) string {
	raw, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if cgroup, ok := strings.CutPrefix(line, "0::"); ok && validCgroup(id, cgroup) {
			return cgroup
		}
	}
	return ""
}

func killCgroup(root, id, cgroup string, self int) {
	if !validCgroup(id, cgroup) {
		return
	}
	procs := filepath.Join(root, filepath.FromSlash(cgroup), "cgroup.procs")
	for range cgroupPasses {
		raw, err := os.ReadFile(procs)
		if err != nil {
			return
		}
		killed := 0
		for _, field := range strings.Fields(string(raw)) {
			if pid, err := strconv.Atoi(field); err == nil && pid > 1 && pid != self {
				_ = syscall.Kill(pid, syscall.SIGKILL)
				killed++
			}
		}
		if killed == 0 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}
