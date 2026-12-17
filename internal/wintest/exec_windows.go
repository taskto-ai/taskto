package wintest

import "os/exec"

func execNet(args ...string) ([]byte, error) {
	return exec.Command("net", args...).CombinedOutput()
}
