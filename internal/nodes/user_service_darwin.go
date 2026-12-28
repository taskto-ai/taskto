package nodes

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"

	"golang.org/x/sys/unix"
)

const keepAwakeProgram = "caffeinate"

func newProductionUserHost(uid int, home string, out io.Writer) userServiceHost {
	backend := launchdBackend{
		tool:    runUserTool(userToolEnv(uid, os.Getenv)),
		uid:     uid,
		plist:   filepath.Join(home, "Library", "LaunchAgents", launchdLabel+".plist"),
		log:     filepath.Join(nodeStatePath(home), "logs", nodeLogName),
		version: func() (string, error) { return unix.Sysctl("kern.osproductversion") },
		arch:    runtime.GOARCH,
	}
	return userServiceHost{
		euid:       os.Geteuid,
		terminal:   func() bool { return isTerminal(0) && isTerminal(1) },
		privileges: productionAccountRules(nodeStatePath(home)).check,
		marker:     filepath.Dir(supervisorMetadataPath),
		home:       home,
		backend:    backend,
		openState:  OpenNodeState,
		program:    openRunningProgram,
		out:        out,
	}
}

func isTerminal(fd int) bool {
	_, err := unix.IoctlGetTermios(fd, unix.TIOCGETA)
	return err == nil
}

func openRunningProgram() (*os.File, error) {
	path, err := os.Executable()
	if err != nil {
		return nil, err
	}
	return os.Open(path)
}

func releaseQuarantine(file *os.File) error {
	err := unix.Fremovexattr(int(file.Fd()), "com.apple.quarantine")
	if err != nil && !errors.Is(err, unix.ENOATTR) {
		return err
	}
	return nil
}
