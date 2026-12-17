package nodes

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"

	"golang.org/x/sys/unix"
)

const (
	readinessName  = "ready.json"
	readinessLimit = 1024
)

var (
	errNoProcess    = errors.New("no such process")
	errPairNotReady = fmt.Errorf("%w: the supervisor has not recorded the node as bound to the installed program", errDaemonNotRunning)

	processStartForm = regexp.MustCompile(`^[0-9]{1,12}\.[0-9]{6}$`)
)

type readinessRecord struct {
	CDHash string       `json:"cdhash"`
	Node   nodeIdentity `json:"node"`
	Daemon nodeIdentity `json:"daemon"`
}

func (i nodeIdentity) valid() bool {
	return i.PID > 1 && i.Version != 0 && processStartForm.MatchString(i.Start)
}

func (r readinessRecord) valid() bool {
	return isHexDigest(r.CDHash, 40) && r.Node.valid() && r.Daemon.valid() && r.Node.PID != r.Daemon.PID
}

func processGone(err error) bool {
	return errors.Is(err, errNoProcess) || errors.Is(err, unix.ESRCH) || errors.Is(err, unix.ENOENT)
}

func identifyProcess(pid int) (nodeIdentity, error) {
	if pid <= 0 || pid > math.MaxInt32 {
		return nodeIdentity{}, fmt.Errorf("%w: %d", errNoProcess, pid)
	}
	id := int32(pid)
	start, err := processStartTime(id)
	if err != nil {
		return nodeIdentity{}, err
	}
	version, err := processPIDVersion(pid)
	if err != nil {
		return nodeIdentity{}, err
	}
	return nodeIdentity{PID: id, Start: start, Version: version}, nil
}

func (p daemonPaths) loadReadiness() (readinessRecord, bool, error) {
	data, err := p.records().read(readinessName, readinessLimit)
	if errors.Is(err, unix.ENOENT) {
		return readinessRecord{}, false, nil
	}
	if err != nil {
		return readinessRecord{}, false, err
	}
	var r readinessRecord
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if dec.Decode(&r) != nil || !r.valid() {
		return readinessRecord{}, false, errors.New("invalid readiness record of the supervisor")
	}
	if canonical, err := json.Marshal(r); err != nil || !bytes.Equal(canonical, data) {
		return readinessRecord{}, false, errors.New("invalid readiness record form of the supervisor")
	}
	return r, true, nil
}

func (p daemonPaths) saveReadiness(r readinessRecord) error {
	if !r.valid() {
		return errors.New("refusing to record a node that is not whole")
	}
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return p.records().replace(readinessName, data)
}

func (p daemonPaths) removeReadiness() error { return p.records().remove(readinessName) }
