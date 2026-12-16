package nodes

import (
	"fmt"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

const (
	supervisorMetadataPath = "/etc/taskto/node/supervisor.json"
	GateStatePath          = "/var/lib/taskto/node-gate"
	pairControlDir         = "/run/taskto-node"
	nodeExecutable         = "/usr/local/libexec/taskto/taskto"
	nodeCopyDir            = "/usr/local/libexec/taskto"
	nodeUnitDir            = "/etc/systemd/system"
	nodeUnitName           = "taskto-node.service"
	pathOpenFlag           = unix.O_PATH
	socketCloseOnExec      = unix.SOCK_CLOEXEC
)

var nodeStateSteps = []nodeStateStep{
	{".local", ownedNotWritable},
	{"state", ownedNotWritable},
	{"taskto", privateOfThisUser},
	{"node", privateOfThisUser},
}

func nodeCLISearchDirs(home string) []string {
	return []string{filepath.Join(home, ".local", "bin"), "/usr/local/bin", "/usr/bin", "/bin"}
}

func descriptorIsPipe(fd int) bool {
	var fs unix.Statfs_t
	return unix.Fstatfs(fd, &fs) == nil && fs.Type == unix.PIPEFS_MAGIC
}

func renameNoReplace(dir int, from, to string) error {
	return unix.Renameat2(dir, from, dir, to, unix.RENAME_NOREPLACE)
}

func socketIsUnixDomain(fd int) bool {
	domain, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_DOMAIN)
	return err == nil && domain == unix.AF_UNIX
}

func socketPeerUID(fd int) (uint32, error) {
	cred, err := unix.GetsockoptUcred(fd, unix.SOL_SOCKET, unix.SO_PEERCRED)
	if err != nil {
		return 0, err
	}
	return cred.Uid, nil
}

func socketpairCloseOnExec(domain, kind, proto int) ([2]int, error) {
	return unix.Socketpair(domain, kind, proto)
}

func enableSocketCredentials(fd int) error {
	return unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_PASSCRED, 1)
}

var removeAll = os.RemoveAll

func fullSync(fd int) error {
	return unix.Fsync(fd)
}

func canonicalInstallPath(path string) string {
	return path
}

func removeDirectoryEntry(parentFD int, name string) error {
	return removeAll(fmt.Sprintf("/proc/self/fd/%d/%s", parentFD, name))
}
