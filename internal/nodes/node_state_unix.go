//go:build linux || darwin

package nodes

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"strconv"
)

var effectiveUID = os.Geteuid

var betweenStateCheckAndOpen = func(*os.Root, string) {}

var lookupHome = func(uid int) (string, error) {
	u, err := user.LookupId(strconv.Itoa(uid))
	if err != nil {
		return "", err
	}
	return u.HomeDir, nil
}

type NodeState struct {
	Root *os.Root
	Path string

	work workGuard
}

func (s *NodeState) Close() error {
	if s == nil || s.Root == nil {
		return nil
	}
	return s.Root.Close()
}

type nodeStateStep struct {
	name  string
	check func(os.FileInfo) bool
}

func nodeStatePath(home string) string {
	parts := []string{home}
	for _, step := range nodeStateSteps {
		parts = append(parts, step.name)
	}
	return filepath.Join(parts...)
}

func OpenNodeState() (*NodeState, error) {
	uid := effectiveUID()
	if uid == 0 {
		return nil, errors.New("the node never runs as root")
	}
	home, err := lookupHome(uid)
	if err != nil {
		return nil, fmt.Errorf("the account's home directory is unknown: %w", err)
	}
	if !filepath.IsAbs(home) || filepath.Clean(home) != home {
		return nil, errors.New("the account's home directory is not an absolute, clean path")
	}
	held, err := os.OpenRoot(home)
	if err != nil {
		return nil, err
	}
	for _, step := range nodeStateSteps {
		next, err := descendHeld(held, step.name, step.check)
		held.Close()
		if err != nil {
			return nil, err
		}
		held = next
	}
	return &NodeState{Root: held, Path: nodeStatePath(home)}, nil
}

func ownedNotWritable(info os.FileInfo) bool {
	return info.IsDir() && info.Mode().Perm()&0o022 == 0 && ownedByThisUser(info)
}

func privateOfThisUser(info os.FileInfo) bool {
	return info.IsDir() && info.Mode().Perm() == 0o700 && ownedByThisUser(info)
}

func descendHeld(parent *os.Root, name string, ok func(os.FileInfo) bool) (*os.Root, error) {
	seen, err := parent.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		if err = parent.Mkdir(name, 0o700); err != nil {
			return nil, err
		}
		seen, err = parent.Lstat(name)
	}
	if err != nil {
		return nil, err
	}
	if !ok(seen) {
		return nil, fmt.Errorf("%s is not a directory of this user that only they can change", name)
	}
	betweenStateCheckAndOpen(parent, name)
	child, err := parent.OpenRoot(name)
	if err != nil {
		return nil, err
	}
	held, err := child.Stat(".")
	if err != nil || !ok(held) || !os.SameFile(seen, held) {
		child.Close()
		return nil, fmt.Errorf("%s changed while it was opened", name)
	}
	return child, nil
}
