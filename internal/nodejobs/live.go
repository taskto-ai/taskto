package nodejobs

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

func Live(root string) (int, error) {
	entries, err := os.ReadDir(root)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	running := 0
	for _, entry := range entries {
		dir := filepath.Join(root, entry.Name())
		if !entry.IsDir() || !ValidID(entry.Name()) {
			continue
		}
		if state, err := readState(dir); err != nil || state.Status != Running {
			continue
		}
		release, err := holdLock(filepath.Join(dir, lockName))
		if err != nil {
			running++
			continue
		}
		release()
	}
	return running, nil
}
