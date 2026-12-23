package winsec

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

const (
	sharedTries = 6
	sharedPause = 10 * time.Millisecond
)

func (p Private) OpenShared(dir, name string) (*os.File, error) {
	w := walk{shareWrites: true}
	defer w.close()
	if err := w.parent(dir, name, p, true); err != nil {
		return nil, err
	}
	return p.openFile(w.path+`\`+name, true, windows.OPEN_EXISTING)
}

func WaitShared(use func() error) error {
	for try := 1; ; try++ {
		err := use()
		if try == sharedTries || !mayPass(err) {
			return err
		}
		time.Sleep(sharedPause << (try - 1))
	}
}

func mayPass(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, ErrWrite)
}
