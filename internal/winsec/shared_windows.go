package winsec

import (
	"errors"
	"time"

	"golang.org/x/sys/windows"
)

func WaitShared(use func() error) error {
	start := time.Now()
	return waitShared(use, mayPass, func() time.Duration { return time.Since(start) }, time.Sleep)
}

func mayPass(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, ErrWrite)
}
