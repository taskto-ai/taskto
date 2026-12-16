//go:build unix

package cliworker

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"syscall"
)

func (w *Worker) checkLegacyOwners(base int) error {
	users, err := w.legacyDirs()
	if err != nil {
		return err
	}
	lo, hi := int64(base)+firstHome, int64(base)+maxHome
	for _, user := range users {
		fi, err := os.Lstat(w.cfg.Layout.legacy(user))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok {
			return errors.New("cliworker: can't tell who owns the directories from before homes")
		}
		if uid := int64(st.Uid); uid >= lo && uid < hi {
			return fmt.Errorf("cliworker: u%d, from before homes, belongs to uid %d, which -uid-base %d would give a new account: start the worker with the UID base it had before, or on a new volume", user, uid, base)
		}
	}
	return nil
}
