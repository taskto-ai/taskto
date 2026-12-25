package winsec

import (
	"errors"
	"time"

	"golang.org/x/sys/windows"
)

const (
	sharedWait  = 2 * time.Second
	sharedPause = 5 * time.Millisecond
)

func WaitShared(use func() error) error {
	start := time.Now()
	for try := 0; ; try++ {
		err := use()
		if !mayPass(err) || time.Since(start) > sharedWait {
			return err
		}
		time.Sleep(sharedPause * time.Duration(1+try%4))
	}
}

func mayPass(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, ErrWrite)
}
