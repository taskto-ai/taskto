//go:build unix

package privcheck

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
)

const maxPathSteps = 128

var errPathSteps = errors.New("it has too many steps")

func ownedByRoot(name string) error {
	if !filepath.IsAbs(name) || filepath.Clean(name) != name {
		return fmt.Errorf("%s is not an exact path", name)
	}
	return ownedByRootFrom("/", strings.Split(strings.TrimPrefix(name, "/"), "/"))
}

func ownedByRootFrom(at string, rest []string) error {
	if err := onlyRootChanges(at); err != nil {
		return err
	}
	for steps := 0; len(rest) > 0; steps++ {
		if steps == maxPathSteps {
			return errPathSteps
		}
		step := rest[0]
		rest = rest[1:]
		if step == "" || step == "." {
			continue
		}
		if step == ".." {
			at = filepath.Dir(at)
			continue
		}
		next := filepath.Join(at, step)
		info, err := os.Lstat(next)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&fs.ModeSymlink == 0 {
			if err := onlyRootChanges(next); err != nil {
				return err
			}
			at = next
			continue
		}
		if !ofRoot(info) {
			return fmt.Errorf("%s is not root's", next)
		}
		target, err := os.Readlink(next)
		if err != nil {
			return err
		}
		if filepath.IsAbs(target) {
			at = "/"
		}
		rest = append(strings.Split(target, "/"), rest...)
	}
	return nil
}

func ofRoot(info fs.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == 0
}

func onlyRootChanges(name string) error {
	info, err := os.Lstat(name)
	if err != nil {
		return err
	}
	if !ofRoot(info) {
		return fmt.Errorf("%s is not root's", name)
	}
	if info.Mode().Perm()&0o022 != 0 || unix.Access(name, unix.W_OK) == nil {
		return fmt.Errorf("%s can be written by others than root", name)
	}
	return nil
}
