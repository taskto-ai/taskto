package winsec

import "time"

const (
	sharedWait  = 2 * time.Second
	sharedPause = 5 * time.Millisecond
)

func waitShared(use func() error, mayPass func(error) bool, since func() time.Duration, sleep func(time.Duration)) error {
	for try := 0; ; try++ {
		err := use()
		if err == nil || !mayPass(err) || since() > sharedWait {
			return err
		}
		sleep(sharedPause * time.Duration(1+try%4))
	}
}
