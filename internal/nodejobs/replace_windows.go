package nodejobs

import (
	"errors"
	"os"
	"time"

	"golang.org/x/sys/windows"
)

const replaceWait = 3 * time.Second

func replaceFile(from, to string) error {
	end := time.Now().Add(replaceWait)
	for {
		err := os.Rename(from, to)
		if err == nil || !heldOpen(err) || !time.Now().Before(end) {
			return err
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func heldOpen(err error) bool {
	return errors.Is(err, windows.ERROR_ACCESS_DENIED) || errors.Is(err, windows.ERROR_SHARING_VIOLATION)
}
