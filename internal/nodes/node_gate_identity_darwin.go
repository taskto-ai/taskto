//go:build darwin

package nodes

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"slices"
	"strconv"
	"time"
)

const (
	nodeGateIDLow         = 300
	nodeGateIDHigh        = 399
	nodeGateDscl          = "/usr/bin/dscl"
	nodeGateIDProgram     = "/usr/bin/id"
	nodeGateLookupTimeout = 10 * time.Second
	nodeGateLookupLimit   = 4096
)

var errNodeGateAccount = errors.New("the gate's account cannot be trusted")

type linkGate struct {
	UID    uint32
	Groups []uint32
}

type linkGateFunc func(ctx context.Context) (linkGate, error)

type gateLookupFunc func(ctx context.Context, program string, args ...string) ([]byte, error)

func systemLinkGate(ctx context.Context) (linkGate, error) {
	return lookupLinkGate(ctx, runGateLookup, witnessGateAccount)
}

func runGateLookup(ctx context.Context, program string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, nodeGateLookupTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Env = []string{"LC_ALL=C"}
	cmd.Dir = "/"
	out, err := cmd.Output()
	if err != nil {
		return nil, err
	}
	if len(out) > nodeGateLookupLimit {
		return nil, errNodeGateAccount
	}
	return out, nil
}

func lookupLinkGate(ctx context.Context, run gateLookupFunc, account string) (linkGate, error) {
	out, err := run(ctx, nodeGateDscl, ".", "-read", "/Users/"+account, "UniqueID")
	if err != nil {
		return linkGate{}, fmt.Errorf("%w: read the account: %w", errNodeGateAccount, err)
	}
	uid, ok := parseGateUID(out)
	if !ok {
		return linkGate{}, fmt.Errorf("%w: unexpected account record", errNodeGateAccount)
	}
	out, err = run(ctx, nodeGateIDProgram, "-G", account)
	if err != nil {
		return linkGate{}, fmt.Errorf("%w: read the account's groups: %w", errNodeGateAccount, err)
	}
	groups, ok := parseGateGroups(out)
	if !ok {
		return linkGate{}, fmt.Errorf("%w: unexpected group list", errNodeGateAccount)
	}
	return linkGate{UID: uid, Groups: groups}, nil
}

func parseGateUID(out []byte) (uint32, bool) {
	text, ok := bytes.CutPrefix(out, []byte("UniqueID: "))
	if !ok {
		return 0, false
	}
	text, ok = bytes.CutSuffix(text, []byte("\n"))
	if !ok {
		return 0, false
	}
	return parseDecimalID(string(text))
}

func parseGateGroups(out []byte) ([]uint32, bool) {
	text, ok := bytes.CutSuffix(out, []byte("\n"))
	if !ok || len(text) == 0 {
		return nil, false
	}
	var groups []uint32
	for _, field := range bytes.Split(text, []byte(" ")) {
		gid, ok := parseDecimalID(string(field))
		if !ok {
			return nil, false
		}
		groups = append(groups, gid)
	}
	return groups, true
}

func parseDecimalID(text string) (uint32, bool) {
	if text == "" || len(text) > 10 || (len(text) > 1 && text[0] == '0') {
		return 0, false
	}
	for _, c := range text {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseUint(text, 10, 32)
	if err != nil || n > math.MaxInt32 {
		return 0, false
	}
	return uint32(n), true
}

func (i linkGate) trusted(own, low, high uint32) error {
	if i.UID == 0 || i.UID < low || i.UID > high || i.UID == own {
		return errNodeLinkUntrusted
	}
	return nil
}

func (i linkGate) writesAncestor(gid uint32) bool {
	return slices.Contains(i.Groups, gid)
}
