//go:build unix && !linux

package nodejobs

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
)

func psProgram() string {
	for _, path := range []string{"/bin/ps", "/usr/bin/ps"} {
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			return path
		}
	}
	return ""
}

func currentEntries() []entry {
	program := psProgram()
	if program == "" {
		return nil
	}
	cmd := exec.Command(program, "-axo", "pid=,ppid=,pgid=,stat=,lstart=")
	cmd.Env = []string{"LC_ALL=C"}
	raw, err := cmd.Output()
	if err != nil {
		return nil
	}
	var entries []entry
	for _, line := range strings.Split(string(raw), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 5 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		ppid, err2 := strconv.Atoi(fields[1])
		pgid, err3 := strconv.Atoi(fields[2])
		if err1 != nil || err2 != nil || err3 != nil {
			continue
		}
		entries = append(entries, entry{pid: pid, ppid: ppid, pgid: pgid, zombie: strings.HasPrefix(fields[3], "Z"), start: strings.Join(fields[4:], " ")})
	}
	return entries
}
