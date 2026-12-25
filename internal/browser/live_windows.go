package browser

import (
	"errors"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

func Live(state string) ([]Kind, error) {
	var live []Kind
	for _, kind := range []Kind{Personal, Testing} {
		lock, err := os.Open(filepath.Join(DesktopPaths(state).Root, string(kind)+".lock"))
		switch {
		case err == nil:
			_ = lock.Close()
		case errors.Is(err, windows.ERROR_SHARING_VIOLATION):
			live = append(live, kind)
		case !errors.Is(err, os.ErrNotExist):
			return nil, err
		}
	}
	return live, nil
}
