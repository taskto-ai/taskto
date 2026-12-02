package nodes

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"strconv"

	"golang.org/x/sys/unix"
)

const gateSocketFD = 3
const gateNodePIDEnv = "TASKTO_GATE_NODE_PID"

func prepareGateChild(ctx context.Context, gateUID, gateGID, nodeUID, nodeGID uint32, home string, socket *os.File, nodePID int) (*exec.Cmd, error) {
	if ctx == nil || gateUID == 0 || gateGID == 0 || nodeUID == 0 || nodeGID == 0 || gateUID == ^uint32(0) || gateGID == ^uint32(0) || nodeUID == ^uint32(0) || nodeGID == ^uint32(0) || gateUID == nodeUID || gateGID == nodeGID || socket == nil {
		return nil, errors.New("invalid gate identity or socket")
	}
	return prepareGateChildAt(ctx, gateUID, gateGID, nodeUID, nodeGID, home, socket, nodePID, supervisorMetadataPath)
}

func prepareGateChildAt(ctx context.Context, gateUID, gateGID, nodeUID, nodeGID uint32, home string, socket *os.File, nodePID int, path string) (*exec.Cmd, error) {
	if ctx == nil || socket == nil || nodePID <= 0 || nodePID > math.MaxInt32 {
		return nil, errors.New("invalid gate configuration")
	}
	metadata, err := readSupervisorMetadataAt(path)
	if err != nil {
		return nil, fmt.Errorf("gate launch metadata: %w", err)
	}
	if metadata != (supervisorMetadata{gateUID, gateGID, nodeUID, nodeGID, home}) {
		return nil, errors.New("gate launch metadata mismatch")
	}
	fd := int(socket.Fd())
	domain, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_DOMAIN)
	if err != nil || domain != unix.AF_UNIX {
		return nil, errors.New("invalid gate socket domain")
	}
	kind, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_TYPE)
	if err != nil || kind != unix.SOCK_STREAM {
		return nil, errors.New("invalid gate socket type")
	}
	peer, err := unix.Getpeername(fd)
	if err != nil {
		return nil, errors.New("invalid gate socket peer")
	}
	if _, ok := peer.(*unix.SockaddrUnix); !ok {
		return nil, errors.New("invalid gate socket peer")
	}
	cmd := exec.CommandContext(ctx, nodeExecutable, "internal-gate-bootstrap")
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C", gateMetadataFingerprintEnv + "=" + metadata.fingerprint(), gateNodePIDEnv + "=" + strconv.Itoa(nodePID)}
	cmd.ExtraFiles = []*os.File{socket, socket}
	return cmd, nil
}
