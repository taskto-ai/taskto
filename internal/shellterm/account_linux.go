package shellterm

import (
	"context"
	"os"
	"os/exec"
	"strconv"
)

func accountEntries(ctx context.Context, uid int) (string, error) {
	cmd := exec.CommandContext(ctx, "/usr/bin/getent", "passwd", strconv.Itoa(uid))
	cmd.Env = []string{"LC_ALL=C"}
	if out, err := cmd.Output(); err == nil {
		return string(out), nil
	}
	raw, err := os.ReadFile("/etc/passwd")
	return string(raw), err
}
