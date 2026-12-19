package wintest

import (
	"context"
	"os/exec"
)

func execNet(args ...string) ([]byte, error) {
	return exec.CommandContext(context.Background(), "net", args...).CombinedOutput()
}
