package browser

import "golang.org/x/sys/unix"

const (
	statZombie  = 5
	flagExiting = 0x2000
)

func listGroupMembers(pgid int) ([]groupMember, error) {
	all, err := unix.SysctlKinfoProcSlice("kern.proc.pgrp", pgid)
	if err != nil {
		return nil, err
	}
	members := make([]groupMember, 0, len(all))
	for _, p := range all {
		members = append(members, groupMember{
			uid:     int(p.Eproc.Pcred.P_ruid),
			dead:    p.Proc.P_stat == statZombie,
			exiting: p.Proc.P_flag&flagExiting != 0,
		})
	}
	return members, nil
}
