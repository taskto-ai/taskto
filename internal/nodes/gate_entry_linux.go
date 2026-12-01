package nodes

import (
	"errors"
	"fmt"

	"golang.org/x/sys/unix"
)

const supervisorMetadataPath = "/etc/taskto/node/supervisor.json"

// gateBootstrapEntry is only for a disposable privileged child. Its caller must exit on error.
func gateBootstrapEntry() error {
	return gateBootstrapEntryAt(supervisorMetadataPath, bootstrapGate)
}

func gateBootstrapEntryAt(path string, bootstrap func(uint32, uint32, uint32, uint32, string) error) error {
	if unix.Getuid() != 0 || unix.Geteuid() != 0 {
		return errors.New("gate entry requires root")
	}
	metadata, err := readSupervisorMetadataAt(path)
	if err != nil {
		return fmt.Errorf("gate entry metadata: %w", err)
	}
	domain, err := unix.GetsockoptInt(gateSocketFD, unix.SOL_SOCKET, unix.SO_DOMAIN)
	if err != nil || domain != unix.AF_UNIX {
		return errors.New("invalid gate entry socket domain")
	}
	kind, err := unix.GetsockoptInt(gateSocketFD, unix.SOL_SOCKET, unix.SO_TYPE)
	if err != nil || kind != unix.SOCK_STREAM {
		return errors.New("invalid gate entry socket type")
	}
	peer, err := unix.Getpeername(gateSocketFD)
	if err != nil {
		return errors.New("invalid gate entry socket peer")
	}
	if _, ok := peer.(*unix.SockaddrUnix); !ok {
		return errors.New("invalid gate entry socket peer")
	}
	return bootstrap(metadata.GateUID, metadata.GateGID, metadata.NodeUID, metadata.NodeGID, metadata.NodeHome)
}
