package shellterm

import (
	"errors"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"syscall"
)

func processes() ([]entry, error) {
	dirs, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	var entries []entry
	for _, dir := range dirs {
		pid, err := strconv.Atoi(dir.Name())
		if err != nil {
			continue
		}
		raw, err := os.ReadFile("/proc/" + dir.Name() + "/stat")
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ESRCH) || errors.Is(err, fs.ErrPermission) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if e, ok := parseStat(pid, string(raw)); ok {
			entries = append(entries, e)
		}
	}
	return entries, nil
}

func parseStat(pid int, stat string) (entry, bool) {
	fields := strings.Fields(stat[strings.LastIndexByte(stat, ')')+1:])
	if len(fields) < 20 {
		return entry{}, false
	}
	ppid, err1 := strconv.Atoi(fields[1])
	sid, err2 := strconv.Atoi(fields[3])
	if err1 != nil || err2 != nil {
		return entry{}, false
	}
	return entry{pid: pid, ppid: ppid, sid: sid, zombie: fields[0] == "Z" || fields[0] == "X", start: fields[19]}, true
}
