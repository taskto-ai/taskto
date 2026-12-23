package shellterm

import (
	"context"
	"os/exec"
)

func accountEntries(ctx context.Context, _ int) (string, error) {
	cmd := exec.CommandContext(ctx, "/usr/bin/id", "-P")
	cmd.Env = []string{"LC_ALL=C"}
	out, err := cmd.Output()
	return string(out), err
}
