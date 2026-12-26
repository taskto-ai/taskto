//go:build unix

package browser

import (
	"errors"
	"io/fs"
	"os"
)

func Live(state string) ([]Kind, error) {
	root, err := os.OpenRoot(DesktopPaths(state).Root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	var live []Kind
	for _, kind := range []Kind{Personal, Testing} {
		if rec, found, err := readRecord(root, kind); found && err == nil && rec.verdict() != verdictStale {
			live = append(live, kind)
		}
	}
	return live, nil
}
