package nodes

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	launchctlProgram = "/bin/launchctl"
	codesignProgram  = "/usr/bin/codesign"
	toolBudget       = 30 * time.Second
	toolOutputLimit  = 64 << 10
	toolMessageLimit = 200
	codeIdentifier   = "ai.taskto.node"

	launchctlNoDomain  = 112
	launchctlNoService = 113
)

var errToolRefused = errors.New("a program or argument outside the closed list was refused")

type toolExit struct {
	code int
	out  string
}

func (e *toolExit) Error() string {
	return fmt.Sprintf("the command exited with status %d: %s", e.code, e.out)
}

type toolFunc func(args ...string) (string, error)

var launchctlVerbs = map[string]bool{"print": true, "print-disabled": true, "bootstrap": true, "bootout": true, "kickstart": true}

var codesignShapes = map[string]bool{
	"--verify --strict":    true,
	"-d --verbose=4":       true,
	"-d --entitlements :-": true,
	"--force --options runtime --identifier " + codeIdentifier + " -s -": true,
}

func runLaunchctl(args ...string) (string, error) {
	return runLaunchctlWithin(context.Background(), args...)
}

func runLaunchctlWithin(ctx context.Context, args ...string) (string, error) {
	if len(args) == 0 || !launchctlVerbs[args[0]] {
		return "", errToolRefused
	}
	for _, arg := range args {
		if arg == "" || strings.ContainsAny(arg, "\x00\n") {
			return "", errToolRefused
		}
	}
	return runClosedToolWithin(ctx, launchctlProgram, args)
}

func launchctlWithin(ctx context.Context) toolFunc {
	return func(args ...string) (string, error) { return runLaunchctlWithin(ctx, args...) }
}

func runCodesign(args ...string) (string, error) {
	if len(args) < 2 || !codesignShapes[strings.Join(args[:len(args)-1], " ")] || !filepath.IsAbs(args[len(args)-1]) || strings.ContainsAny(args[len(args)-1], "\x00\n") {
		return "", errToolRefused
	}
	return runClosedTool(codesignProgram, args)
}

func runClosedTool(program string, args []string) (string, error) {
	return runClosedToolWithin(context.Background(), program, args)
}

func runClosedToolWithin(parent context.Context, program string, args []string) (string, error) {
	ctx, cancel := context.WithTimeout(parent, toolBudget)
	defer cancel()
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C"}
	cmd.Dir = "/"
	cmd.WaitDelay = dsclKillDelay
	out := &cappedBuffer{limit: toolOutputLimit, cancel: cancel}
	cmd.Stdout, cmd.Stderr = out, out
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case out.over:
		return "", errDsclOutput
	case errors.As(err, &exit):
		text := strings.TrimSpace(out.buf.String())
		if len(text) > toolMessageLimit {
			text = text[:toolMessageLimit]
		}
		return "", &toolExit{code: exit.ExitCode(), out: text}
	case err != nil:
		return "", fmt.Errorf("run %s: %w", filepath.Base(program), err)
	}
	return out.buf.String(), nil
}

var (
	systemJobPID     = regexp.MustCompile(`(?m)^\tpid = ([0-9]{1,10})$`)
	systemJobRunning = regexp.MustCompile(`(?m)^\tstate = running$`)
)

func (e *toolExit) absent() bool {
	return e.code == launchctlNoDomain || e.code == launchctlNoService
}

func (t toolFunc) domainExists(domain string) (bool, error) {
	_, err := t("print", domain)
	var exit *toolExit
	switch {
	case errors.Is(err, errDsclOutput):
		return true, nil
	case errors.As(err, &exit) && exit.absent():
		return false, nil
	case err != nil:
		return false, err
	}
	return true, nil
}

func (t toolFunc) loaded(target string) (string, bool, error) {
	out, err := t("print", target)
	var exit *toolExit
	switch {
	case errors.Is(err, errDsclOutput):
		return "", true, nil
	case errors.As(err, &exit) && exit.absent():
		return "", false, nil
	case err != nil:
		return "", false, err
	}
	return out, true, nil
}

func systemJobProcess(printed string) (int, bool) {
	found := systemJobPID.FindStringSubmatch(printed)
	if found == nil || !systemJobRunning.MatchString(printed) {
		return 0, false
	}
	pid, err := strconv.Atoi(found[1])
	return pid, err == nil && pid > 1
}

func (t toolFunc) disabled(domain, label string) (bool, error) {
	listed, err := t("print-disabled", domain)
	if err != nil {
		return false, err
	}
	for _, m := range launchdDisabled.FindAllStringSubmatch(listed, -1) {
		if m[1] == label {
			return m[2] == "disabled" || m[2] == "true", nil
		}
	}
	return false, nil
}
