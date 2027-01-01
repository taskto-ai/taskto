package winsec

import (
	"errors"
	"testing"
	"time"
)

var (
	errHeld  = errors.New("held")
	errOther = errors.New("other")
)

type fakeWait struct {
	tries  int
	waited time.Duration
}

func (w *fakeWait) run(answers func(try int) error) error {
	use := func() error {
		w.tries++
		return answers(w.tries)
	}
	held := func(err error) bool { return errors.Is(err, errHeld) }
	return waitShared(use, held, func() time.Duration { return w.waited }, func(d time.Duration) { w.waited += d })
}

func TestAHeldFileIsTriedAgainUntilItIsFree(t *testing.T) {
	var w fakeWait
	err := w.run(func(try int) error {
		if try < 4 {
			return errHeld
		}
		return nil
	})
	if err != nil || w.tries != 4 || w.waited != 6*sharedPause {
		t.Fatalf("%v after %d tries and %s", err, w.tries, w.waited)
	}
}

func TestAnyOtherFailureEndsTheWaitAtOnce(t *testing.T) {
	for held := range 3 {
		var w fakeWait
		err := w.run(func(try int) error {
			if try <= held {
				return errHeld
			}
			return errOther
		})
		if !errors.Is(err, errOther) || w.tries != held+1 {
			t.Errorf("%v after %d tries, %d of them held", err, w.tries, held)
		}
	}
}

func TestAFileThatStaysHeldEndsTheWaitWithItsOwnError(t *testing.T) {
	var w fakeWait
	err := w.run(func(int) error { return errHeld })
	if !errors.Is(err, errHeld) || w.waited <= sharedWait || w.waited > sharedWait+4*sharedPause {
		t.Fatalf("%v after %s", err, w.waited)
	}
}
