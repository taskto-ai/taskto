package nodes

import (
	"errors"
	"os"

	"golang.org/x/sys/unix"
)

const maxProcessGroups = 16

type processIDs struct {
	ruid, euid, suid uint32
	rgid, svgid      uint32
	groups           []uint32
}

func readProcessIDs(pid int) (processIDs, error) {
	info, err := unix.SysctlKinfoProc("kern.proc.pid", pid)
	if err != nil {
		return processIDs{}, err
	}
	if int(info.Proc.P_pid) != pid || info.Eproc.Ucred.Ngroups < 0 || int(info.Eproc.Ucred.Ngroups) > maxProcessGroups {
		return processIDs{}, errors.New("no such process")
	}
	cred := info.Eproc.Pcred
	return processIDs{
		ruid:   cred.P_ruid,
		euid:   info.Eproc.Ucred.Uid,
		suid:   cred.P_svuid,
		rgid:   cred.P_rgid,
		svgid:  cred.P_svgid,
		groups: append([]uint32(nil), info.Eproc.Ucred.Groups[:info.Eproc.Ucred.Ngroups]...),
	}, nil
}

func onlyGroup[T ~int | ~uint32](groups []T, gid uint32) bool {
	return len(groups) == 0 || (len(groups) == 1 && sameID(int(groups[0]), gid))
}

func gateProcessIDsMatch(ids processIDs, egid int, groups []int, uid, gid uint32) bool {
	return gateIDsMatch(int(ids.ruid), int(ids.euid), int(ids.suid), int(ids.rgid), egid, int(ids.svgid), uid, gid) &&
		onlyGroup(ids.groups, gid) && onlyGroup(groups, gid)
}

func checkSelfGateIDs(uid, gid uint32) error {
	ids, err := readProcessIDs(os.Getpid())
	if err != nil {
		return errors.New("gate identity verification failed")
	}
	groups, err := unix.Getgroups()
	if err != nil || !gateProcessIDsMatch(ids, unix.Getegid(), groups, uid, gid) {
		return errors.New("gate identity verification failed")
	}
	return nil
}

func verifiedGateSocket() (*os.File, gateMetadata, error) {
	file := os.NewFile(uintptr(gateSocketFD), "gate socket")
	ok := false
	defer func() {
		if !ok {
			_ = file.Close()
		}
	}()
	metadata, err := readGateMetadata()
	if err != nil {
		return nil, gateMetadata{}, err
	}
	if err := checkSelfGateIDs(metadata.GateUID, metadata.GateGID); err != nil {
		return nil, gateMetadata{}, err
	}
	if err := verifyInheritedPair(gateSocketFD, 0); err != nil {
		return nil, gateMetadata{}, errors.New("invalid gate socket")
	}
	peer, err := unix.Getpeername(gateSocketFD)
	if err != nil {
		return nil, gateMetadata{}, errors.New("invalid gate socket peer")
	}
	if _, isUnix := peer.(*unix.SockaddrUnix); !isUnix {
		return nil, gateMetadata{}, errors.New("invalid gate socket peer")
	}
	ok = true
	return file, metadata, nil
}
