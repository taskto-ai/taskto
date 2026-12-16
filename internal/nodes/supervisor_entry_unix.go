//go:build linux || darwin

package nodes

import (
	"context"
	"errors"
	"fmt"

	"golang.org/x/sys/unix"
)

func SupervisorEntry(ctx context.Context) error {
	return supervisorEntryAt(ctx, supervisorMetadataPath, unix.Getuid, unix.Geteuid, CheckHandoffPolicy, runNodePair)
}

func supervisorEntryAt(ctx context.Context, path string, uid, euid func() int, preflight func() error, run func(context.Context, uint32, uint32, uint32, uint32, string) error) error {
	if uid() != 0 || euid() != 0 {
		return errors.New("supervisor entry requires root")
	}
	metadata, err := readSupervisorMetadataAt(path)
	if err != nil {
		return fmt.Errorf("supervisor entry metadata: %w", err)
	}
	if err := preflight(); err != nil {
		return fmt.Errorf("supervisor entry handoff policy: %w", err)
	}
	return run(ctx, metadata.NodeUID, metadata.NodeGID, metadata.GateUID, metadata.GateGID, metadata.NodeHome)
}
