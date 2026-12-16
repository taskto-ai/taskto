package nodes

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

const (
	supervisorMetadataPath = "/Library/Application Support/taskto/node/supervisor.json"
	GateStatePath          = "/Library/Application Support/taskto/node-gate"
	pairControlDir         = "/private/var/run/taskto-node"
	nodeExecutable         = "/Library/Application Support/taskto/node/libexec/taskto"
	nodeCopyDir            = "/Library/Application Support/taskto/node/libexec"
	pathOpenFlag           = unix.O_RDONLY
	socketCloseOnExec      = 0
)

var ErrMacOSUnsupported = errors.New("the paired-computer node needs Linux until the macOS port is finished")

var nodeStateSteps = []nodeStateStep{
	{"Library", ownedNotWritable},
	{"Application Support", ownedNotWritable},
	{"taskto", privateOfThisUser},
	{"node", privateOfThisUser},
}

func nodeCLISearchDirs(home string) []string {
	return []string{filepath.Join(home, ".local", "bin"), "/opt/homebrew/bin", "/usr/local/bin", "/usr/bin", "/bin"}
}

func descriptorIsPipe(fd int) bool {
	var st unix.Stat_t
	return unix.Fstat(fd, &st) == nil && st.Mode&unix.S_IFMT == unix.S_IFIFO
}

func renameNoReplace(dir int, from, to string) error {
	return unix.RenameatxNp(dir, from, dir, to, unix.RENAME_EXCL)
}

func socketIsUnixDomain(fd int) bool {
	name, err := unix.Getsockname(fd)
	if err != nil {
		return false
	}
	_, ok := name.(*unix.SockaddrUnix)
	return ok
}

func socketPeerUID(fd int) (uint32, error) {
	cred, err := unix.GetsockoptXucred(fd, unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
	if err != nil {
		return 0, err
	}
	return cred.Uid, nil
}

func socketpairCloseOnExec(domain, kind, proto int) ([2]int, error) {
	syscall.ForkLock.Lock()
	defer syscall.ForkLock.Unlock()
	fds, err := unix.Socketpair(domain, kind, proto)
	if err != nil {
		return fds, err
	}
	unix.CloseOnExec(fds[0])
	unix.CloseOnExec(fds[1])
	return fds, nil
}

func enableSocketCredentials(int) error {
	return nil
}

func bootstrapGate(supervisorMetadata, int32) error {
	return ErrMacOSUnsupported
}

func checkGateStateEntryWith(string, supervisorMetadata, uint32, uint32, func(string) error) error {
	return ErrMacOSUnsupported
}

func prepareNodeChild(context.Context, uint32, uint32, *supervisorIPC) (*exec.Cmd, error) {
	return nil, ErrMacOSUnsupported
}

func DiscoverDisplay() ([]string, error) {
	return nil, ErrMacOSUnsupported
}

func ProtectNodeForHandoff() error {
	return ErrMacOSUnsupported
}

func verifyInstalledAccounts() (supervisorMetadata, error) {
	return supervisorMetadata{}, ErrMacOSUnsupported
}

func verifiedLifecycle(func() (supervisorMetadata, error), uint32, uint32, uint32, uint32, string, func(context.Context) error) func(context.Context) error {
	return func(context.Context) error { return ErrMacOSUnsupported }
}

func openGateHome(string, uint32) (int, error) {
	return -1, ErrMacOSUnsupported
}

var systemLinkRoots = []string{"/var", "/tmp", "/etc"}

func fullSync(fd int) error {
	for {
		_, err := unix.FcntlInt(uintptr(fd), unix.F_FULLFSYNC, 0)
		switch {
		case err == nil:
			return nil
		case errors.Is(err, unix.EINTR):
		case errors.Is(err, unix.ENOTSUP):
			return unix.Fsync(fd)
		default:
			return err
		}
	}
}

func canonicalInstallPath(path string) string {
	for _, root := range systemLinkRoots {
		if path == root || strings.HasPrefix(path, root+"/") {
			return "/private" + path
		}
	}
	return path
}

func removeDirectoryEntry(parentFD int, name string) error {
	fd, err := unix.Openat(parentFD, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	dir := os.NewFile(uintptr(fd), name)
	names, err := dir.Readdirnames(-1)
	if err != nil {
		_ = dir.Close()
		return err
	}
	for _, child := range names {
		var st unix.Stat_t
		if err = unix.Fstatat(fd, child, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
			break
		}
		if st.Mode&unix.S_IFMT == unix.S_IFDIR {
			err = removeDirectoryEntry(fd, child)
		} else {
			err = unix.Unlinkat(fd, child, 0)
		}
		if err != nil {
			break
		}
	}
	if closeErr := dir.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return unix.Unlinkat(parentFD, name, unix.AT_REMOVEDIR)
}
