//go:build linux || darwin

package nodes

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"taskto.ai/taskto/internal/privcheck"
)

var nodePrivilegeBudget = 4 * time.Second

var errNodeRoot = errors.New("the paired computer's node must not run as root")

var errNodeIdentity = errors.New("the paired computer's node must run as the one ordinary account it started as")

func refuseRoot() error {
	if unix.Getuid() == 0 || unix.Geteuid() == 0 {
		return errNodeRoot
	}
	return nil
}

type accountIDs struct{ uid, euid, gid, egid int }

func currentIDs() accountIDs {
	return accountIDs{unix.Getuid(), unix.Geteuid(), unix.Getgid(), unix.Getegid()}
}

var startedAs = currentIDs()

func (started accountIDs) ordinary(now accountIDs) error {
	switch {
	case now.uid == 0 || now.euid == 0:
		return errNodeRoot
	case now.uid != now.euid || now.gid != now.egid || now != started:
		return errNodeIdentity
	}
	return nil
}

func checkNodeIdentity() error { return startedAs.ordinary(currentIDs()) }

func checkNodePrivileges() error {
	if err := refuseRoot(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), nodePrivilegeBudget)
	defer cancel()
	problems := privcheck.Process{Timeout: nodePrivilegeBudget}.Problems(ctx)
	const rule = "the paired computer's node must not be able to act as root"
	switch {
	case len(problems) > 0:
		return fmt.Errorf("%s: %s", rule, strings.Join(problems, "; "))
	case ctx.Err() != nil:
		return fmt.Errorf("%s: %w", rule, errPrivilegesUnfinished)
	}
	return nil
}

func protectAfterPrivilegeCheck() error {
	if err := checkNodePrivileges(); err != nil {
		return err
	}
	return ProtectNodeForHandoff()
}
