package nodes

import (
	"errors"
	"fmt"
	"os"
	"slices"
)

var errNodeBinding = errors.New("the process in the node's job is not the installed program started from the installed plist")

type nodeIdentity struct {
	PID     int32  `json:"pid"`
	Start   string `json:"start"`
	Version uint32 `json:"version"`
}

type binderProbe struct {
	start     func(pid int32) (string, error)
	path      func(pid int) (string, error)
	arguments func(pid int) (string, []string, error)
	cdhash    func(pid int) (string, error)
	version   func(pid int) (uint32, error)
	protected func(pid int) error
}

var systemBinderProbe = binderProbe{
	start:     processStartTime,
	path:      processPath,
	arguments: processArguments,
	cdhash:    processCDHash,
	version:   processPIDVersion,
	protected: CheckNodeProcessProtection,
}

type nodeBinder struct {
	program string
	plist   string
	cdhash  string
	probe   binderProbe
}

func newNodeBinder(program, plist string, probe binderProbe) (nodeBinder, error) {
	self := os.Getpid()
	path, err := probe.path(self)
	if err != nil || path != program {
		return nodeBinder{}, fmt.Errorf("%w: the supervisor is not the installed program", errNodeBinding)
	}
	cdhash, err := probe.cdhash(self)
	if err != nil {
		return nodeBinder{}, err
	}
	return nodeBinder{program: program, plist: plist, cdhash: cdhash, probe: probe}, nil
}

func (b nodeBinder) refuse(reason string) error { return fmt.Errorf("%w: %s", errNodeBinding, reason) }

func (b nodeBinder) bind(job nodeJobState, recorded string) (nodeIdentity, error) {
	before, err := b.probe.start(job.pid)
	if err != nil {
		return nodeIdentity{}, b.refuse("start time")
	}
	versionBefore, err := b.probe.version(int(job.pid))
	if err != nil || versionBefore == 0 {
		return nodeIdentity{}, b.refuse("pid version")
	}
	if job.plist != b.plist {
		return nodeIdentity{}, b.refuse("plist path")
	}
	if path, err := b.probe.path(int(job.pid)); err != nil || path != b.program {
		return nodeIdentity{}, b.refuse("executable path")
	}
	if cdhash, err := b.probe.cdhash(int(job.pid)); err != nil || recorded == "" || cdhash != recorded || cdhash != b.cdhash {
		return nodeIdentity{}, b.refuse("code directory hash")
	}
	if path, argv, err := b.probe.arguments(int(job.pid)); err != nil || path != b.program || !slices.Equal(argv, []string{b.program, "node", "run"}) {
		return nodeIdentity{}, b.refuse("arguments")
	}
	if err := b.probe.protected(int(job.pid)); err != nil {
		return nodeIdentity{}, errors.Join(errNodeBinding, err)
	}
	versionAfter, err := b.probe.version(int(job.pid))
	if err != nil || versionAfter != versionBefore {
		return nodeIdentity{}, b.refuse("process changed")
	}
	if after, err := b.probe.start(job.pid); err != nil || after != before {
		return nodeIdentity{}, b.refuse("process changed")
	}
	return nodeIdentity{PID: job.pid, Start: before, Version: versionBefore}, nil
}
