package nodes

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
)

const (
	taskAllow = "com.apple.security.get-task-allow"
)

var (
	errProgramSignature = errors.New("the program's code signature is not valid")
	errProgramRuntime   = errors.New("the program does not carry the hardened runtime")
	errProgramTaskAllow = errors.New("the program is signed with get-task-allow")

	cdhashLine         = regexp.MustCompile(`(?m)^CDHash=([0-9a-f]{40})$`)
	codeDirectoryFlags = regexp.MustCompile(`(?m)^CodeDirectory .* flags=0x[0-9a-f]+\(([^)]*)\)`)
)

type programSignature struct {
	cdhash    string
	runtime   bool
	taskAllow bool
}

func (s programSignature) check() error {
	switch {
	case !s.runtime:
		return errProgramRuntime
	case s.taskAllow:
		return errProgramTaskAllow
	}
	return nil
}

func inspectProgram(codesign toolFunc, path string) (programSignature, error) {
	var sig programSignature
	if _, err := codesign("--verify", "--strict", path); err != nil {
		var exit *toolExit
		if errors.As(err, &exit) {
			return sig, errProgramSignature
		}
		return sig, err
	}
	described, err := codesign("-d", "--verbose=4", path)
	if err != nil {
		return sig, err
	}
	hash := cdhashLine.FindStringSubmatch(described)
	flags := codeDirectoryFlags.FindStringSubmatch(described)
	if hash == nil || flags == nil {
		return sig, errProgramSignature
	}
	sig.cdhash = hash[1]
	for _, name := range strings.Split(flags[1], ",") {
		if name == "runtime" {
			sig.runtime = true
		}
	}
	entitlements, err := codesign("-d", "--entitlements", ":-", path)
	var exit *toolExit
	if err != nil && !errors.As(err, &exit) {
		return sig, err
	}
	sig.taskAllow = strings.Contains(entitlements, taskAllow)
	return sig, nil
}

func ensureHardenedProgram(codesign toolFunc, path string) (string, error) {
	sig, err := inspectProgram(codesign, path)
	if err != nil || sig.check() != nil {
		if _, err = codesign("--force", "--options", "runtime", "--identifier", codeIdentifier, "-s", "-", path); err != nil {
			return "", fmt.Errorf("sign the copy of the program: %w", err)
		}
		if sig, err = inspectProgram(codesign, path); err != nil {
			return "", err
		}
		if err = sig.check(); err != nil {
			return "", err
		}
	}
	return sig.cdhash, nil
}

func inspectRunningProgram(pid int) (string, error) {
	flags, err := codeSigningStatus(pid)
	if err != nil {
		return "", err
	}
	if err = checkSigningFlags(flags); err != nil {
		return "", err
	}
	return processCDHash(pid)
}
