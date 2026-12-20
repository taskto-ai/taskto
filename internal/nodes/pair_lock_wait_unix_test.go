//go:build linux || darwin

package nodes

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"
)

func holdPairLockFor(t *testing.T, dir string, hold time.Duration) {
	t.Helper()
	holder, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = holder.Close() })
	release, err := (gateCredentials{holder}).lock()
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(hold)
		release()
	}()
}

func openStateDir(t *testing.T, dir string) *os.File {
	t.Helper()
	state, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = state.Close() })
	return state
}

func TestAPairingStartedWhileTheGateReadsTheRecordPairsInsteadOfBeingBusy(t *testing.T) {
	dir := t.TempDir()
	holdPairLockFor(t, dir, 300*time.Millisecond)
	status, _ := redeemAndKeep(t.Context(), gateCredentials{openStateDir(t, dir)}, testPairRequest(), func(context.Context, pairRequest) (pairedNode, error) {
		return pairedNode{credential: testCredential(), phrase: "amber moon river", account: testAccount}, nil
	})
	if status != pairPaired {
		t.Fatalf("status: %d", status)
	}
}

func TestAPairingWhileAnotherOneHoldsTheLockPastTheWaitIsBusy(t *testing.T) {
	previous := pairLockWait
	pairLockWait = 100 * time.Millisecond
	t.Cleanup(func() { pairLockWait = previous })
	dir := t.TempDir()
	holdPairLockFor(t, dir, 2*time.Second)
	redeemed := false
	status, _ := redeemAndKeep(t.Context(), gateCredentials{openStateDir(t, dir)}, testPairRequest(), func(context.Context, pairRequest) (pairedNode, error) {
		redeemed = true
		return pairedNode{}, errors.New("x")
	})
	if status != pairBusy || redeemed {
		t.Fatalf("status %d, redeemed %v", status, redeemed)
	}
}

func TestAnUninstallThatMeetsAShortReadOfTheRecordRemovesTheCredential(t *testing.T) {
	dir := t.TempDir()
	state := openStateDir(t, dir)
	if err := (gateCredentials{state}).write(testCredential()); err != nil {
		t.Fatal(err)
	}
	holdPairLockFor(t, dir, 300*time.Millisecond)
	unlock, err := removeCredential(state)
	if err != nil {
		t.Fatalf("remove: %v", err)
	}
	unlock()
	if exists, err := (gateCredentials{state}).exists(); err != nil || exists {
		t.Fatalf("the credential is still there: %v %v", exists, err)
	}
}
