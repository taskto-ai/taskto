package nodes

import (
	"io"
	"os"
	"os/user"
	"path/filepath"
	"strconv"

	"golang.org/x/sys/unix"
)

const keepAwakeProgram = "systemd-inhibit"

func newProductionUserHost(uid int, home string, out io.Writer) userServiceHost {
	login := ""
	if u, err := user.LookupId(strconv.Itoa(uid)); err == nil {
		login = u.Username
	}
	backend := systemdBackend{
		tool:       runUserTool(userToolEnv(uid, os.Getenv)),
		login:      login,
		lingerFile: filepath.Join("/var/lib/systemd/linger", login),
		hasSystemd: func() bool {
			var st unix.Stat_t
			return unix.Lstat("/run/systemd/system", &st) == nil && st.Mode&unix.S_IFMT == unix.S_IFDIR
		},
		dropIns: userUnitSearchDirs(home),
	}
	return userServiceHost{
		euid:       os.Geteuid,
		terminal:   func() bool { return isTerminal(0) && isTerminal(1) },
		privileges: checkNodePrivileges,
		marker:     filepath.Dir(supervisorMetadataPath),
		home:       home,
		backend:    backend,
		openState:  OpenNodeState,
		program:    openRunningProgram,
		out:        out,
	}
}

func releaseQuarantine(*os.File) error { return nil }
