package nodes

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

type busyThenFree struct {
	busy  int
	tries atomic.Int32
}

func (b *busyThenFree) lock() (func(), error) {
	if int(b.tries.Add(1)) <= b.busy {
		return nil, errGatePairBusy
	}
	return func() {}, nil
}

func (b *busyThenFree) exists() (bool, error) { return false, nil }

func (b *busyThenFree) write(string) error { return nil }

func withoutPairLockWait(t *testing.T) {
	t.Helper()
	previous := pairLockWait
	pairLockWait = 0
	t.Cleanup(func() { pairLockWait = previous })
}

func TestALockHeldForAMomentIsWaitedForAndNotReportedAsAnotherPairing(t *testing.T) {
	store := &busyThenFree{busy: 3}
	unlock, err := lockWithin(t.Context(), store, 5*time.Second)
	if err != nil {
		t.Fatalf("lock: %v", err)
	}
	unlock()
	if got := store.tries.Load(); got != 4 {
		t.Fatalf("tries: %d", got)
	}
}

func TestALockHeldBeyondTheWaitIsBusy(t *testing.T) {
	store := &busyThenFree{busy: 1 << 30}
	started := time.Now()
	_, err := lockWithin(t.Context(), store, 100*time.Millisecond)
	if !errors.Is(err, errGatePairBusy) {
		t.Fatalf("lock: %v", err)
	}
	if time.Since(started) < 100*time.Millisecond {
		t.Fatal("gave up before the wait was over")
	}
}

func TestACanceledContextEndsTheWaitForTheLock(t *testing.T) {
	store := &busyThenFree{busy: 1 << 30}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	started := time.Now()
	_, err := lockWithin(ctx, store, time.Minute)
	if !errors.Is(err, errGatePairBusy) || time.Since(started) > 5*time.Second {
		t.Fatalf("lock: %v after %v", err, time.Since(started))
	}
}

func TestOtherLockFailuresAreNotRetried(t *testing.T) {
	store := &fakeCredentials{lockErr: errors.New("x")}
	if _, err := lockWithin(t.Context(), store, time.Minute); err == nil || errors.Is(err, errGatePairBusy) {
		t.Fatalf("lock: %v", err)
	}
}

func TestAPairingThatMeetsAShortReadOfTheRecordStillPairs(t *testing.T) {
	store := &busyThenFree{busy: 2}
	status, _ := redeemAndKeep(t.Context(), store, testPairRequest(), func(context.Context, pairRequest) (pairedNode, error) {
		return pairedNode{credential: testCredential(), phrase: "amber moon river", account: testAccount}, nil
	})
	if status != pairPaired {
		t.Fatalf("status: %d", status)
	}
}

func TestABusyFolderIsRetriedAndReportedAsBusy(t *testing.T) {
	withoutPairLockWait(t)
	store := &fakeCredentials{lockErr: errGateFolderBusy}
	started := time.Now()
	if _, err := lockWithin(t.Context(), store, 100*time.Millisecond); !errors.Is(err, errGateFolderBusy) || time.Since(started) < 100*time.Millisecond {
		t.Fatalf("lock: %v after %v", err, time.Since(started))
	}
	status, _ := redeemAndKeep(t.Context(), store, testPairRequest(), nil)
	if status != pairBusy {
		t.Fatalf("status: %v", status)
	}
}
