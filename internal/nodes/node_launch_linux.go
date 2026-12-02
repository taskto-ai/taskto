package nodes

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"syscall"
)

const (
	nodeExecutable  = "/usr/local/libexec/taskto/taskto"
	nodeSocketFD    = 3
	nodeReadinessFD = 4
	nodeIdentityFD  = 5
)

func prepareNodeChild(ctx context.Context, uid, gid uint32, ipc *supervisorIPC) (*exec.Cmd, error) {
	if ctx == nil || uid == 0 || gid == 0 || uid == ^uint32(0) || gid == ^uint32(0) || ipc == nil || ipc.nodeSocket == nil || ipc.readinessWriter == nil || ipc.identityReader == nil {
		return nil, errors.New("invalid node identity or IPC")
	}
	cmd := exec.CommandContext(ctx, nodeExecutable, "node", "run")
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LANG=C"}
	cmd.ExtraFiles = []*os.File{ipc.nodeSocket, ipc.readinessWriter, ipc.identityReader}
	cmd.SysProcAttr = &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: uid, Gid: gid, Groups: []uint32{}}}
	return cmd, nil
}
