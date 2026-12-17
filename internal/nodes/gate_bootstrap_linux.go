package nodes

import (
	"errors"
	"fmt"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

var (
	setGateResgid  = syscall.Setresgid
	gatePasswdPath = "/etc/passwd"
)

func bootstrapGate(metadata supervisorMetadata, nodePID int32) error {
	return bootstrapGateWith(metadata, nodePID, func() error {
		return unix.Exec(nodeExecutable, []string{nodeExecutable, "node", "gate"}, []string{"PATH=/usr/bin:/bin", "LANG=C"})
	})
}

func bootstrapGateWith(metadata supervisorMetadata, nodePID int32, execGate func() error) error {
	gateUID, gateGID, nodeUID, nodeGID, home := metadata.GateUID, metadata.GateGID, metadata.NodeUID, metadata.NodeGID, metadata.NodeHome
	if gateUID == 0 || gateGID == 0 || nodeUID == 0 || nodeGID == 0 || gateUID == ^uint32(0) || gateGID == ^uint32(0) || nodeUID == ^uint32(0) || nodeGID == ^uint32(0) || gateUID == nodeUID || gateGID == nodeGID || !filepath.IsAbs(home) || filepath.Clean(home) != home || home == "/" {
		return errors.New("invalid gate bootstrap identity or home")
	}
	if err := gateKernelPolicy(); err != nil {
		return err
	}
	runtime.LockOSThread()
	if unix.Geteuid() != 0 || unix.Getuid() != 0 {
		return errors.New("gate bootstrap requires root")
	}
	socketType, err := unix.GetsockoptInt(gateSocketFD, unix.SOL_SOCKET, unix.SO_TYPE)
	if err != nil || socketType != unix.SOCK_STREAM {
		return errors.New("invalid gate bootstrap socket")
	}
	if err := checkGatePairPipes(); err != nil {
		return err
	}
	if err := unix.CloseRange(gateSocketFD+1, ^uint(0), unix.CLOSE_RANGE_CLOEXEC); err != nil {
		return fmt.Errorf("mark gate descriptors close-on-exec: %w", err)
	}
	for _, fd := range []int{gatePairRequestFD, gatePairReplyFD} {
		if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETFD, 0); err != nil {
			return fmt.Errorf("keep gate pairing descriptor: %w", err)
		}
	}
	var socket, reserved unix.Stat_t
	if unix.Fstat(gateSocketFD, &socket) != nil || unix.Fstat(gateMetadataFD, &reserved) != nil ||
		reserved.Mode&unix.S_IFMT != unix.S_IFSOCK || reserved.Dev != socket.Dev || reserved.Ino != socket.Ino {
		return errors.New("invalid gate metadata reservation")
	}
	if err := installGateMetadata(gateMetadata{metadata, nodePID}); err != nil {
		return err
	}
	defer func() { _ = unix.Close(gateMetadataFD) }()
	if err := unix.Unshare(unix.CLONE_NEWNS); err != nil {
		return fmt.Errorf("create gate mount namespace: %w", err)
	}
	if err := unix.Mount("", "/", "", unix.MS_REC|unix.MS_PRIVATE, ""); err != nil {
		return fmt.Errorf("make gate mounts private: %w", err)
	}
	homeFD, err := openGateHome(home, nodeUID)
	if err != nil {
		return err
	}
	defer func() { _ = unix.Close(homeFD) }()
	if err := checkGateHome(home, homeFD); err != nil {
		return err
	}
	if err := verifyAccountsOnHome(metadata, accountWitnessPath, gatePasswdPath, homeFD); err != nil {
		return err
	}
	if err := unix.Mount("tmpfs", fmt.Sprintf("/proc/self/fd/%d", homeFD), "tmpfs", unix.MS_NOSUID|unix.MS_NODEV|unix.MS_NOEXEC, "mode=000,size=4096"); err != nil {
		return fmt.Errorf("hide gate home: %w", err)
	}
	if err := syscall.Setgroups([]int{}); err != nil {
		return fmt.Errorf("clear gate groups: %w", err)
	}
	if err := setGateResgid(int(gateGID), int(gateGID), int(gateGID)); err != nil {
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
	if err != nil || !gateIDsMatch(ruid, euid, suid, rgid, egid, sgid, gateUID, gateGID) || len(groups) != 0 {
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

func gateKernelPolicy() error {
	var u unix.Utsname
	if err := unix.Uname(&u); err != nil {
		return fmt.Errorf("gate kernel policy: %w", err)
	}
	release := unix.ByteSliceToString(u.Release[:])
	parts := strings.SplitN(release, ".", 3)
	if len(parts) < 2 {
		return errors.New("unsupported gate kernel")
	}
	major, e1 := strconv.Atoi(parts[0])
	minor, e2 := strconv.Atoi(parts[1])
	if e1 != nil || e2 != nil || major < 5 || (major == 5 && minor < 11) {
		return errors.New("unsupported gate kernel")
	}
	return nil
}
