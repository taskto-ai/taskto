package nodes

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"time"

	"golang.org/x/sys/unix"
)

var ErrHandoffPolicy = errors.New("protected handoff policy unavailable or insufficient")

var ErrNodeNotProtected = errors.New("node process is not protected")

const (
	csValid        uint32 = 0x00000001
	csGetTaskAllow uint32 = 0x00000004
	csRuntime      uint32 = 0x00010000
	csDebugged     uint32 = 0x10000000
	pTraced        int32  = 0x00000800

	csrutilPath     = "/usr/bin/csrutil"
	csrutilBudget   = 5 * time.Second
	sipEnabledReply = "System Integrity Protection status: enabled.\n"
)

type handoffProbe struct {
	sip     func() error
	signing func(pid int) (uint32, error)
	traced  func(pid int) (bool, error)
	started func(pid int) (unix.Timeval, error)
	deny    func() error
}

var systemProbe = handoffProbe{
	sip:     readSystemIntegrityProtection,
	signing: codeSigningStatus,
	traced:  processTraced,
	started: processStarted,
	deny:    unix.PtraceDenyAttach,
}

func CheckHandoffPolicy() error {
	return systemProbe.checkPolicy()
}

func ProtectNodeForHandoff() error {
	return systemProbe.protect()
}

func CheckNodeProcessProtection(pid int) error {
	return systemProbe.checkProcess(pid)
}

func (p handoffProbe) checkPolicy() error {
	if err := p.sip(); err != nil {
		return err
	}
	flags, err := p.signing(os.Getpid())
	if err != nil {
		return fmt.Errorf("%w: code signing status: %w", ErrHandoffPolicy, err)
	}
	if err := checkSigningFlags(flags); err != nil {
		return fmt.Errorf("%w: %w", ErrHandoffPolicy, err)
	}
	return nil
}

func (p handoffProbe) protect() error {
	if err := p.deny(); err != nil {
		return fmt.Errorf("%w: deny attach: %w", ErrNodeNotProtected, err)
	}
	if err := p.checkPolicy(); err != nil {
		return err
	}
	return p.checkTraced(os.Getpid())
}

func (p handoffProbe) checkProcess(pid int) error {
	before, err := p.started(pid)
	if err != nil {
		return fmt.Errorf("%w: start time: %w", ErrNodeNotProtected, err)
	}
	flags, err := p.signing(pid)
	if err != nil {
		return fmt.Errorf("%w: code signing status: %w", ErrNodeNotProtected, err)
	}
	if err := checkSigningFlags(flags); err != nil {
		return fmt.Errorf("%w: %w", ErrNodeNotProtected, err)
	}
	if err := p.checkTraced(pid); err != nil {
		return err
	}
	after, err := p.started(pid)
	if err != nil {
		return fmt.Errorf("%w: start time: %w", ErrNodeNotProtected, err)
	}
	if after != before {
		return fmt.Errorf("%w: the process changed while it was checked", ErrNodeNotProtected)
	}
	return nil
}

func (p handoffProbe) checkTraced(pid int) error {
	traced, err := p.traced(pid)
	if err != nil {
		return fmt.Errorf("%w: trace status: %w", ErrNodeNotProtected, err)
	}
	if traced {
		return fmt.Errorf("%w: a trace is in progress", ErrNodeNotProtected)
	}
	return nil
}

func checkSigningFlags(flags uint32) error {
	switch {
	case flags&csValid == 0:
		return errors.New("the code signature is not valid")
	case flags&csRuntime == 0:
		return errors.New("the program does not carry the hardened runtime")
	case flags&csGetTaskAllow != 0:
		return errors.New("the program is signed with get-task-allow")
	case flags&csDebugged != 0:
		return errors.New("the process has been debugged")
	}
	return nil
}

func readSystemIntegrityProtection() error {
	ctx, cancel := context.WithTimeout(context.Background(), csrutilBudget)
	defer cancel()
	cmd := exec.CommandContext(ctx, csrutilPath, "status")
	cmd.Env = []string{}
	out, err := cmd.Output()
	if err != nil {
		return fmt.Errorf("%w: system integrity protection status: %w", ErrHandoffPolicy, err)
	}
	return checkSIPReply(out)
}

func checkSIPReply(out []byte) error {
	if !bytes.Equal(out, []byte(sipEnabledReply)) {
		return fmt.Errorf("%w: system integrity protection must be on", ErrHandoffPolicy)
	}
	return nil
}
