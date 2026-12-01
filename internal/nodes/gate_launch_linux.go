package nodes

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
)

const gateSocketFD = 3

func prepareGateChild(ctx context.Context, gateUID, gateGID, nodeUID, nodeGID uint32, socket *os.File) (*exec.Cmd, error) {
	if ctx == nil || gateUID == 0 || gateGID == 0 || nodeUID == 0 || nodeGID == 0 || gateUID == ^uint32(0) || gateGID == ^uint32(0) || nodeUID == ^uint32(0) || nodeGID == ^uint32(0) || gateUID == nodeUID || gateGID == nodeGID || socket == nil {
		return nil, errors.New("invalid gate identity or socket")
	}
	cmd := exec.CommandContext(ctx, nodeExecutable, "node", "gate")
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C"}
	cmd.ExtraFiles = []*os.File{socket}
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: gateUID, Gid: gateGID, Groups: []uint32{}}}
	return cmd, nil
}
