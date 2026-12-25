package whiteboard

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"taskto.ai/taskto/internal/apierr"
)

func waitingRoom() *Service {
	return &Service{decoding: make(chan struct{}, 1), lines: map[int64]*line{}, opts: Options{ImageWait: imageWait}}
}

func TestOnePersonsImagesDontHoldUpAnothers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := waitingRoom()
		var order []int64
		for _, user := range []int64{1, 1, 1, 1, 2} {
			go func() {
				done, err := s.takeTurn(t.Context(), user)
				if err != nil {
					t.Error(err)
					return
				}
				order = append(order, user)
				time.Sleep(time.Second)
				done()
			}()
			synctest.Wait()
		}
		time.Sleep(time.Minute)
		synctest.Wait()
		if len(order) != 5 || order[1] != 2 {
			t.Errorf("the turns went to %v: the second person waited for more than one image", order)
		}
		if len(s.lines) != 0 || len(s.decoding) != 0 {
			t.Errorf("%d lines and %d turns are left", len(s.lines), len(s.decoding))
		}
	})
}

func TestAnImageThatWaitsTooLongIsToBeSentAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		s := waitingRoom()
		held, err := s.takeTurn(t.Context(), 1)
		if err != nil {
			t.Fatal(err)
		}
		for name, user := range map[string]int64{"the same person": 1, "another person": 2} {
			started := time.Now()
			_, err := s.takeTurn(t.Context(), user)
			var busy *apierr.Error
			if !errors.As(err, &busy) || busy.Code != apierr.CodeBusyRetry || busy.Status != 503 || time.Since(started) != imageWait {
				t.Errorf("%s: %v after %v", name, err, time.Since(started))
			}
		}
		gone, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err := s.takeTurn(gone, 2); !errors.Is(err, context.Canceled) {
			t.Errorf("a request that ended: %v", err)
		}
		held()
		done, err := s.takeTurn(t.Context(), 2)
		if err != nil {
			t.Fatal(err)
		}
		done()
	})
}
