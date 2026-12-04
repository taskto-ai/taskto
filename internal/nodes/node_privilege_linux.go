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

const nodePrivilegeCommand = 1500 * time.Millisecond

var nodePrivilegeBudget = 4 * time.Second

var errNodeRoot = errors.New("the paired computer's node must not run as root")

func refuseRoot() error {
	if unix.Getuid() == 0 || unix.Geteuid() == 0 {
		return errNodeRoot
	}
	return nil
}

func checkNodePrivileges() error {
	if err := refuseRoot(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), nodePrivilegeBudget)
	defer cancel()
	problems := privcheck.Process{Timeout: nodePrivilegeCommand}.Problems(ctx)
	if ctx.Err() != nil {
		problems = append(problems, "the check did not finish in time")
	}
	if len(problems) > 0 {
		return fmt.Errorf("the paired computer's node must not be able to act as root: %s", strings.Join(problems, "; "))
	}
	return nil
}

func protectAfterPrivilegeCheck() error {
	if err := checkNodePrivileges(); err != nil {
		return err
	}
	return ProtectNodeForHandoff()
}
