package shellterm

import (
	"fmt"

	"golang.org/x/sys/unix"
)

const stateZombie = 5

func processes() ([]entry, error) {
	all, err := unix.SysctlKinfoProcSlice("kern.proc.all")
	if err != nil {
		return nil, err
	}
	entries := make([]entry, 0, len(all))
	for _, p := range all {
		pid := int(p.Proc.P_pid)
		sid, err := unix.Getsid(pid)
		if err != nil {
			sid = 0
		}
		started := p.Proc.P_starttime
		entries = append(entries, entry{
			pid: pid, ppid: int(p.Eproc.Ppid), sid: sid, zombie: p.Proc.P_stat == stateZombie,
			start: fmt.Sprintf("%d.%06d", started.Sec, started.Usec),
		})
	}
	return entries, nil
}
