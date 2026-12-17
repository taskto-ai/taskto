package nodes

import "taskto.ai/taskto/internal/cliworker"

var (
	pathWritableByACL       = cliworker.PathWritableByACL
	descriptorWritableByACL = cliworker.DescriptorWritableByACL
)

func checkPathACL(path string) error {
	if writable, err := pathWritableByACL(path); err != nil || writable {
		return errUntrustedInstallPath
	}
	return nil
}

func checkDescriptorACL(fd int) error {
	if writable, err := descriptorWritableByACL(fd); err != nil || writable {
		return errUntrustedInstallPath
	}
	return nil
}
