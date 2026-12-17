package nodes

import (
	"errors"
	"fmt"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

const (
	sandboxExecPath    = "/usr/bin/sandbox-exec"
	maxGateDescriptors = 1 << 20
)

var setGateGID = syscall.Setgid

type gateExec func(path string, argv, env []string) error

func bootstrapGate(metadata supervisorMetadata, nodePID int32) error {
	return bootstrapGateWith(metadata, nodePID, nodeExecutable, []string{"node", "gate"}, unix.Exec)
}

func bootstrapGateWith(metadata supervisorMetadata, nodePID int32, program string, args []string, execGate gateExec) error {
	gateUID, gateGID, nodeUID, nodeGID, home := metadata.GateUID, metadata.GateGID, metadata.NodeUID, metadata.NodeGID, metadata.NodeHome
	if gateUID == 0 || gateGID == 0 || nodeUID == 0 || nodeGID == 0 || gateUID == ^uint32(0) || gateGID == ^uint32(0) || nodeUID == ^uint32(0) || nodeGID == ^uint32(0) || gateUID == nodeUID || gateGID == nodeGID || !filepath.IsAbs(home) || filepath.Clean(home) != home || home == "/" {
		return errors.New("invalid gate bootstrap identity or home")
	}
	profile, err := gateSandboxProfile(home)
	if err != nil {
		return err
	}
	if unix.Geteuid() != 0 || unix.Getuid() != 0 {
		return errors.New("gate bootstrap requires root")
	}
	socketType, err := unix.GetsockoptInt(gateSocketFD, unix.SOL_SOCKET, unix.SO_TYPE)
	if err != nil || socketType != unix.SOCK_STREAM || !socketIsUnixDomain(gateSocketFD) {
		return errors.New("invalid gate bootstrap socket")
	}
	if err := checkGatePairPipes(); err != nil {
		return err
	}
	var socket, reserved unix.Stat_t
	if unix.Fstat(gateSocketFD, &socket) != nil || unix.Fstat(gateMetadataFD, &reserved) != nil ||
		reserved.Mode&unix.S_IFMT != unix.S_IFSOCK || reserved.Dev != socket.Dev || reserved.Ino != socket.Ino {
		return errors.New("invalid gate metadata reservation")
	}
	homeFD, err := openGateHome(home, nodeUID)
	if err != nil {
		return err
	}
	homeErr := checkGateHome(home, homeFD)
	_ = unix.Close(homeFD)
	if homeErr != nil {
		return homeErr
	}
	if err := markGateDescriptorsCloseOnExec(); err != nil {
		return err
	}
	if err := installGateMetadata(gateMetadata{metadata, nodePID}); err != nil {
		return err
	}
	defer func() { _ = unix.Close(gateMetadataFD) }()
	if err := dropToGate(gateUID, gateGID); err != nil {
		return err
	}
	argv := append([]string{"sandbox-exec", "-p", profile, program}, args...)
	if err := execGate(sandboxExecPath, argv, []string{"PATH=/usr/bin:/bin", "LANG=C"}); err != nil {
		return fmt.Errorf("exec gate: %w", err)
	}
	return nil
}

func dropToGate(uid, gid uint32) error {
	if err := syscall.Setgroups([]int{}); err != nil {
		return fmt.Errorf("clear gate groups: %w", err)
	}
	if err := setGateGID(int(gid)); err != nil {
		return fmt.Errorf("drop gate group: %w", err)
	}
	if err := syscall.Setuid(int(uid)); err != nil {
		return fmt.Errorf("drop gate user: %w", err)
	}
	if err := checkSelfGateIDs(uid, gid); err != nil {
		return err
	}
	if unix.Seteuid(0) == nil {
		return errors.New("gate retains root")
	}
	return nil
}

func gateDescriptorLimit() (int, error) {
	var limit unix.Rlimit
	if err := unix.Getrlimit(unix.RLIMIT_NOFILE, &limit); err != nil {
		return 0, fmt.Errorf("read descriptor limit: %w", err)
	}
	perProcess, err := unix.SysctlUint32("kern.maxfilesperproc")
	if err != nil {
		return 0, fmt.Errorf("read descriptor table size: %w", err)
	}
	top := uint64(maxGateDescriptors)
	if limit.Max < top {
		top = limit.Max
	}
	if uint64(perProcess) < top {
		top = uint64(perProcess)
	}
	return int(top), nil
}

func markGateDescriptorsCloseOnExec() error {
	top, err := gateDescriptorLimit()
	if err != nil {
		return err
	}
	for fd := gateSocketFD + 1; fd < top; fd++ {
		if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETFD, unix.FD_CLOEXEC); err != nil && !errors.Is(err, unix.EBADF) {
			return fmt.Errorf("mark gate descriptors close-on-exec: %w", err)
		}
	}
	for _, fd := range []int{gatePairRequestFD, gatePairReplyFD} {
		if _, err := unix.FcntlInt(uintptr(fd), unix.F_SETFD, 0); err != nil {
			return fmt.Errorf("keep gate pairing descriptor: %w", err)
		}
	}
	return nil
}

func gateSandboxProfile(home string) (string, error) {
	for _, r := range home {
		if r == '"' || r == '\\' || r < 0x20 || r == 0x7f {
			return "", errors.New("invalid gate bootstrap identity or home")
		}
	}
	return `(version 1)(allow default)(deny file-read* (subpath "/Users") (subpath "/Volumes") (subpath "` + home + `"))`, nil
}
