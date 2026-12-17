package nodes

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

const sandboxExecPath = "/usr/bin/sandbox-exec"

var setGateGID = syscall.Setgid

type gateExec func(path string, argv, env []string) error

func bootstrapGate(metadata supervisorMetadata, nodePID int32) error {
	identity, err := nodeIdentityFromEnv(os.Getenv, nodePID)
	if err != nil {
		return err
	}
	return bootstrapGateWith(metadata, nodePID, nodeExecutable, []string{"node", "gate"}, func(path string, argv, env []string) error {
		return unix.Exec(path, argv, append(env, identity.env()...))
	})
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
	if err := verifyGateDescriptors(); err != nil {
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

func gateSandboxProfile(home string) (string, error) {
	for _, r := range home {
		if r == '"' || r == '\\' || r < 0x20 || r == 0x7f {
			return "", errors.New("invalid gate bootstrap identity or home")
		}
	}
	return `(version 1)(allow default)(deny file-read* file-write* (subpath "/Users") (subpath "/Volumes") (subpath "` + home + `"))`, nil
}
