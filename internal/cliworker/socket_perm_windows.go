package cliworker

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/winsec"
)

func staleSocket(mode os.FileMode) bool {
	return mode.Type() == os.ModeSocket || mode.Type() == os.ModeIrregular
}

func restrictSocket(path string, _ os.FileMode) error {
	owner, err := winsec.UserSID(windows.GetCurrentProcessToken())
	if err != nil {
		return err
	}
	policy := winsec.Private{Owner: owner}
	dir := filepath.Dir(path)
	if policy.VerifyPath(dir) != nil {
		if err := policy.Restrict(dir); err != nil {
			return err
		}
	}
	return policy.Restrict(path)
}
