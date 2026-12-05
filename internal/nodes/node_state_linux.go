package nodes

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/user"
	"path/filepath"
	"strconv"

	"taskto.ai/taskto/internal/browser"
)

var effectiveUID = os.Geteuid

var lookupHome = func(uid int) (string, error) {
	u, err := user.LookupId(strconv.Itoa(uid))
	if err != nil {
		return "", err
	}
	return u.HomeDir, nil
}

func NodeStateDir() (string, error) {
	uid := effectiveUID()
	if uid == 0 {
		return "", errors.New("the node never runs as root")
	}
	home, err := lookupHome(uid)
	if err != nil {
		return "", fmt.Errorf("the account's home directory is unknown: %w", err)
	}
	if !filepath.IsAbs(home) || filepath.Clean(home) != home {
		return "", errors.New("the account's home directory is not an absolute, clean path")
	}
	root, err := os.OpenRoot(home)
	if err != nil {
		return "", err
	}
	defer func() { _ = root.Close() }()
	for _, rel := range []string{".local", ".local/state"} {
		if err := ownedNotWritableDir(root, rel); err != nil {
			return "", err
		}
	}
	state, err := root.OpenRoot(".local/state")
	if err != nil {
		return "", err
	}
	defer func() { _ = state.Close() }()
	if err := browser.PrivateDir(state, "taskto/node"); err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "state", "taskto", "node"), nil
}

func ownedNotWritableDir(root *os.Root, rel string) error {
	info, err := root.Lstat(rel)
	if errors.Is(err, fs.ErrNotExist) {
		if err = root.Mkdir(rel, 0o700); err != nil {
			return err
		}
		info, err = root.Lstat(rel)
	}
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm()&0o022 != 0 || !ownedByThisUser(info) {
		return fmt.Errorf("%s is not a directory of this user that only they can change", rel)
	}
	return nil
}
