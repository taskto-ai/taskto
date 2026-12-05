//go:build unix

package nodes

import (
	"io/fs"
	"os"
	"syscall"
)

const homeConnectionOpenFlags = os.O_RDONLY | syscall.O_NONBLOCK | syscall.O_NOFOLLOW

var thisUserID = os.Getuid

func ownedByThisUser(info fs.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && int64(stat.Uid) == int64(thisUserID())
}
