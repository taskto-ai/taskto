//go:build unix

package nodes

import (
	"errors"
	"fmt"
	"io"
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

func homeConnectionFileOK(info fs.FileInfo) bool {
	return info.Mode().IsRegular() && info.Mode().Perm()&^homeConnectionMode == 0 && ownedByThisUser(info)
}

func readStateFile(root *os.Root, name, what string, maxBytes int) ([]byte, bool, error) {
	notOK := fmt.Errorf("%s must be a regular file of this user, with mode 0600", what)
	file, err := root.OpenFile(name, homeConnectionOpenFlags, 0)
	if errors.Is(err, fs.ErrNotExist) {
		if _, present := root.Lstat(name); present == nil {
			return nil, false, notOK
		}
		return nil, false, nil
	}
	if err != nil {
		return nil, false, notOK
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !homeConnectionFileOK(info) {
		return nil, false, notOK
	}
	link, err := root.Lstat(name)
	if err != nil || link.Mode()&fs.ModeSymlink != 0 || !os.SameFile(info, link) {
		return nil, false, notOK
	}
	data, err := io.ReadAll(io.LimitReader(file, int64(maxBytes)+1))
	if err != nil || len(data) > maxBytes {
		return nil, false, fmt.Errorf("%s cannot be read or is too large", what)
	}
	return data, true, nil
}
