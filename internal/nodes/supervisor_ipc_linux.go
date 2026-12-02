package nodes

import (
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

type supervisorIPC struct {
	supervisorSocket *os.File
	nodeSocket       *os.File
	readinessReader  *os.File
	readinessWriter  *os.File
	identityReader   *os.File
	identityWriter   *os.File
}

func newSupervisorIPC() (*supervisorIPC, error) {
	return newSupervisorIPCWith(unix.Socketpair, newReadinessPipe)
}

func newSupervisorIPCWith(socketpair func(int, int, int) ([2]int, error), pipe func() (*os.File, *os.File, error)) (*supervisorIPC, error) {
	fds, err := socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, fmt.Errorf("create supervisor socketpair: %w", err)
	}
	ipc := &supervisorIPC{
		supervisorSocket: os.NewFile(uintptr(fds[0]), "supervisor socket"),
		nodeSocket:       os.NewFile(uintptr(fds[1]), "node socket"),
	}
	if err = unix.SetsockoptInt(fds[0], unix.SOL_SOCKET, unix.SO_PASSCRED, 1); err != nil {
		ipc.close()
		return nil, fmt.Errorf("enable node credentials: %w", err)
	}
	if err = unix.SetsockoptInt(fds[1], unix.SOL_SOCKET, unix.SO_PASSCRED, 1); err != nil {
		ipc.close()
		return nil, fmt.Errorf("enable gate credentials: %w", err)
	}
	ipc.readinessReader, ipc.readinessWriter, err = pipe()
	if err != nil {
		ipc.close()
		return nil, fmt.Errorf("create readiness pipe: %w", err)
	}
	ipc.identityReader, ipc.identityWriter, err = pipe()
	if err != nil {
		ipc.close()
		return nil, fmt.Errorf("create gate identity pipe: %w", err)
	}
	return ipc, nil
}

func (ipc *supervisorIPC) close() {
	for _, file := range []*os.File{ipc.supervisorSocket, ipc.nodeSocket, ipc.readinessReader, ipc.readinessWriter, ipc.identityReader, ipc.identityWriter} {
		if file != nil {
			file.Close()
		}
	}
}
