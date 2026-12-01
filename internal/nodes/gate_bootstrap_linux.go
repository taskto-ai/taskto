package nodes

import (
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"syscall"

	"golang.org/x/sys/unix"
)

func bootstrapGate(gateUID, gateGID, nodeUID, nodeGID uint32, home string) error {
	return bootstrapGateWith(gateUID, gateGID, nodeUID, nodeGID, home, func() error {
		return unix.Exec(nodeExecutable, []string{nodeExecutable, "node", "gate"}, []string{"PATH=/usr/bin:/bin", "LANG=C"})
	})
}

func bootstrapGateWith(gateUID, gateGID, nodeUID, nodeGID uint32, home string, execGate func() error) error {
	if gateUID == 0 || gateGID == 0 || nodeUID == 0 || nodeGID == 0 || gateUID == ^uint32(0) || gateGID == ^uint32(0) || nodeUID == ^uint32(0) || nodeGID == ^uint32(0) || gateUID == nodeUID || gateGID == nodeGID || !filepath.IsAbs(home) || filepath.Clean(home) != home || home == "/" {
		return errors.New("invalid gate bootstrap identity or home")
	}
	resolved, err := filepath.EvalSymlinks(home)
	if err != nil || resolved != home {
		return errors.New("invalid gate bootstrap home")
	}
	var stat unix.Stat_t
	if err := unix.Stat(home, &stat); err != nil || stat.Mode&unix.S_IFMT != unix.S_IFDIR || stat.Uid != nodeUID {
		return errors.New("invalid gate bootstrap home owner or type")
	}
	runtime.LockOSThread()
	if unix.Geteuid() != 0 || unix.Getuid() != 0 {
		return errors.New("gate bootstrap requires root")
	}
	socketType, err := unix.GetsockoptInt(gateSocketFD, unix.SOL_SOCKET, unix.SO_TYPE)
	if err != nil || socketType != unix.SOCK_STREAM {
		return errors.New("invalid gate bootstrap socket")
	}
	if err := unix.CloseRange(gateSocketFD+1, ^uint(0), unix.CLOSE_RANGE_CLOEXEC); err != nil {
		return fmt.Errorf("mark gate descriptors close-on-exec: %w", err)
	}
	if err := unix.Unshare(unix.CLONE_NEWNS); err != nil {
		return fmt.Errorf("create gate mount namespace: %w", err)
	}
	if err := unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""); err != nil {
		return fmt.Errorf("make gate mounts private: %w", err)
	}
	if err := unix.Mount("tmpfs", home, "tmpfs", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, "mode=000,size=4096"); err != nil {
		return fmt.Errorf("hide gate home: %w", err)
	}
	if err := syscall.Setgroups([]int{}); err != nil {
		return fmt.Errorf("clear gate groups: %w", err)
	}
	if err := syscall.Setresgid(int(gateGID), int(gateGID), int(gateGID)); err != nil {
		return fmt.Errorf("drop gate group: %w", err)
	}
	if err := syscall.Setresuid(int(gateUID), int(gateUID), int(gateUID)); err != nil {
		return fmt.Errorf("drop gate user: %w", err)
	}
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("restrict gate privileges: %w", err)
	}
	ruid, euid, suid := unix.Getresuid()
	rgid, egid, sgid := unix.Getresgid()
	groups, err := unix.Getgroups()
	if err != nil || ruid != int(gateUID) || euid != int(gateUID) || suid != int(gateUID) || rgid != int(gateGID) || egid != int(gateGID) || sgid != int(gateGID) || len(groups) != 0 {
		return errors.New("gate identity verification failed")
	}
	header := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	var caps [2]unix.CapUserData
	if err := unix.Capget(&header, &caps[0]); err != nil {
		return fmt.Errorf("read gate capabilities: %w", err)
	}
	for _, cap := range caps {
		if cap.Effective != 0 || cap.Permitted != 0 || cap.Inheritable != 0 {
			return errors.New("gate retains capabilities")
		}
	}
	if err := execGate(); err != nil {
		return fmt.Errorf("exec gate: %w", err)
	}
	return nil
}
