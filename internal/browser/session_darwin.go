package browser

import (
	"context"
	"fmt"
	"os/exec"
	"time"
)

var platformChromeFlags = []string{"--use-mock-keychain"}

const (
	displayNeedsVariable = false
	aquaProbeLimit       = 5 * time.Second
	launchctlProgram     = "/bin/launchctl"
)

func AquaSession() ([]string, error) { return aquaSessionWith(managerName) }

func aquaSessionWith(read func() ([]byte, error)) ([]string, error) {
	out, err := read()
	if err != nil || string(out) != "Aqua\n" {
		return nil, fmt.Errorf("%w: the process is not in a signed-in macOS session", ErrNoDisplay)
	}
	return []string{}, nil
}

func managerName() ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), aquaProbeLimit)
	defer cancel()
	cmd := exec.CommandContext(ctx, launchctlProgram, "managername")
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	return cmd.Output()
}
