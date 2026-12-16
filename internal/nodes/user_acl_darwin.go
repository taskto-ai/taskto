package nodes

import (
	"context"
	"os/exec"
	"regexp"
	"time"
)

var aclAllowLine = regexp.MustCompile(`(?m)^\s*\d+: .*\ballow\b`)

func grantsOthers(path string) (bool, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/ls", "-lde", "--", path)
	cmd.Env = []string{"PATH=/usr/bin:/bin", "LC_ALL=C"}
	out, err := cmd.Output()
	if err != nil {
		return false, err
	}
	return aclAllowLine.Match(out), nil
}
