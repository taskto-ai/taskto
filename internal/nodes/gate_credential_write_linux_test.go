package nodes

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"golang.org/x/sys/unix"
)

func stateDir(t *testing.T) (*os.File, string) {
	t.Helper()
	dir := t.TempDir()
	fd, err := unix.Open(dir, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	state := os.NewFile(uintptr(fd), "gate state")
	t.Cleanup(func() { _ = state.Close() })
	return state, dir
}

func entries(t *testing.T, dir string) []string {
	t.Helper()
	list, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range list {
		names = append(names, e.Name())
	}
	return names
}

func TestGateCredentialIsWrittenNewAndPrivateAndNeverOverwritten(t *testing.T) {
	state, dir := stateDir(t)
	store := gateCredentials{state}
	if exists, err := store.exists(); err != nil || exists {
		t.Fatalf("empty directory: %v %v", exists, err)
	}
	if err := store.write(testCredential()); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, gateCredentialName)
	var st unix.Stat_t
	data, err := os.ReadFile(path)
	if err != nil || string(data) != testCredential() || unix.Stat(path, &st) != nil || st.Mode&07777 != 0600 || st.Nlink != 1 {
		t.Fatalf("file: %q %v %o", data, err, st.Mode)
	}
	if got := entries(t, dir); len(got) != 1 {
		t.Fatalf("a temporary file is left: %v", got)
	}
	if exists, err := store.exists(); err != nil || !exists {
		t.Fatalf("after writing: %v %v", exists, err)
	}
	if err := store.write(strings.Repeat("x", 43)); !errors.Is(err, errGateCredentialExists) {
		t.Fatalf("second write: %v", err)
	}
	if data, _ := os.ReadFile(path); string(data) != testCredential() {
		t.Fatal("the credential was overwritten")
	}
	if got := entries(t, dir); len(got) != 1 {
		t.Fatalf("a refused write left a file: %v", got)
	}
}

func TestGateCredentialAppearingBetweenTheCheckAndTheRenameIsKept(t *testing.T) {
	state, dir := stateDir(t)
	store := gateCredentials{state}
	if exists, _ := store.exists(); exists {
		t.Fatal("exists")
	}
	if err := os.WriteFile(filepath.Join(dir, gateCredentialName), []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := store.write(testCredential()); !errors.Is(err, errGateCredentialExists) {
		t.Fatalf("%v", err)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, gateCredentialName)); string(data) != "other" {
		t.Fatal("overwritten")
	}
}

func TestAnEntryThatIsNotAFileIsUnusableNotPaired(t *testing.T) {
	for name, make := range map[string]func(string) error{
		"directory":     func(p string) error { return os.Mkdir(p, 0700) },
		"dangling link": func(p string) error { return os.Symlink("/nonexistent", p) },
		"fifo":          func(p string) error { return unix.Mkfifo(p, 0600) },
	} {
		state, dir := stateDir(t)
		if err := make(filepath.Join(dir, gateCredentialName)); err != nil {
			t.Fatal(err)
		}
		store := gateCredentials{state}
		if exists, err := store.exists(); !exists || !errors.Is(err, errGateCredentialUnusable) {
			t.Errorf("%s: %v %v", name, exists, err)
		}
		if err := store.write(testCredential()); !errors.Is(err, errGateCredentialExists) {
			t.Errorf("%s: write %v", name, err)
		}
	}
	state, dir := stateDir(t)
	if err := os.WriteFile(filepath.Join(dir, gateCredentialName), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if exists, err := (gateCredentials{state}).exists(); !exists || err != nil {
		t.Fatalf("an empty credential file is a credential, never a fresh start: %v %v", exists, err)
	}
}

func TestGateCredentialWorksThroughAPathOnlyDirectoryAndARestrictiveUmask(t *testing.T) {
	dir := t.TempDir()
	fd, err := unix.Open(dir, unix.O_PATH|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	state := os.NewFile(uintptr(fd), "state")
	defer func() { _ = state.Close() }()
	old := unix.Umask(0277)
	defer unix.Umask(old)
	store := gateCredentials{state}
	if err := store.write(testCredential()); err != nil {
		t.Fatal(err)
	}
	var st unix.Stat_t
	if err := unix.Stat(filepath.Join(dir, gateCredentialName), &st); err != nil || st.Mode&07777 != 0600 {
		t.Fatalf("%v %o", err, st.Mode)
	}
}

func TestOnlyOneGateCheckRedeemsAndSavesAtATime(t *testing.T) {
	state, dir := stateDir(t)
	first, err := (gateCredentials{state}).lock()
	if err != nil {
		t.Fatal(err)
	}
	other, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close() }()
	if _, err := (gateCredentials{other}).lock(); !errors.Is(err, errGatePairBusy) {
		t.Fatalf("second lock: %v", err)
	}
	first()
	unlock, err := (gateCredentials{other}).lock()
	if err != nil {
		t.Fatalf("after release: %v", err)
	}
	unlock()
}

func TestALeftoverTemporaryFileIsNotACredential(t *testing.T) {
	state, dir := stateDir(t)
	if err := os.WriteFile(filepath.Join(dir, ".credential-0123456789abcdef"), []byte(testCredential()), 0600); err != nil {
		t.Fatal(err)
	}
	store := gateCredentials{state}
	if exists, err := store.exists(); err != nil || exists {
		t.Fatalf("%v %v", exists, err)
	}
}

func TestACredentialWhoseDirectoryCannotBeSyncedIsRemovedAndTheRemovalIsSynced(t *testing.T) {
	state, dir := stateDir(t)
	var synced []int
	syncDirectory = func(fd int) error {
		synced = append(synced, fd)
		if len(synced) == 1 {
			return unix.EIO
		}
		if got := entries(t, dir); len(got) != 0 {
			t.Fatalf("the removal was synced before it was made: %v", got)
		}
		return nil
	}
	defer func() { syncDirectory = unix.Fsync }()
	if err := (gateCredentials{state}).write(testCredential()); !errors.Is(err, unix.EIO) {
		t.Fatalf("write: %v", err)
	}
	if len(synced) != 2 || synced[0] != synced[1] || synced[0] == int(state.Fd()) {
		t.Fatalf("the directory was synced through %v, the opener's own is %d", synced, state.Fd())
	}
	if got := entries(t, dir); len(got) != 0 {
		t.Fatalf("a credential that was not made durable was kept: %v", got)
	}
}

func restoreCredentialSeams() {
	syncDirectory = unix.Fsync
	unlinkCredential = func(dir int) error { return unix.Unlinkat(dir, gateCredentialName, 0) }
}

func TestACredentialThatCannotBeRemovedAfterAFailedSyncStaysAndBlocksTheNextPairing(t *testing.T) {
	state, dir := stateDir(t)
	syncDirectory = func(int) error { return unix.EIO }
	unlinkCredential = func(int) error { return unix.EACCES }
	defer restoreCredentialSeams()
	store := gateCredentials{state}
	status, phrase := redeemAndKeep(t.Context(), store, testPairRequest(), func(context.Context, pairRequest) (pairedNode, error) {
		return pairedNode{credential: testCredential(), phrase: "amber moon river", account: testAccount}, nil
	})
	if status != pairFailed || phrase != "" {
		t.Fatalf("status %d %q", status, phrase)
	}
	if _, err := os.Lstat(filepath.Join(dir, gateCredentialName)); err != nil {
		t.Fatalf("the test needs the credential left on disk: %v", err)
	}
	restoreCredentialSeams()
	redeemed := false
	status, _ = redeemAndKeep(t.Context(), store, testPairRequest(), func(context.Context, pairRequest) (pairedNode, error) {
		redeemed = true
		return pairedNode{}, errors.New("x")
	})
	if status != pairAlreadyPaired || redeemed {
		t.Fatalf("next request: status %d, redeemed %v", status, redeemed)
	}
}

func TestAFailureToRemoveACredentialIsReportedWithTheFirstFailure(t *testing.T) {
	state, _ := stateDir(t)
	syncDirectory = func(int) error { return unix.EIO }
	unlinkCredential = func(int) error { return unix.EACCES }
	defer restoreCredentialSeams()
	err := (gateCredentials{state}).write(testCredential())
	if !errors.Is(err, unix.EIO) || !errors.Is(err, unix.EACCES) {
		t.Fatalf("write: %v", err)
	}
}

func TestAFailureToSyncTheRemovalOfACredentialIsReportedWithTheFirstFailure(t *testing.T) {
	state, _ := stateDir(t)
	syncDirectory = func(int) error { return unix.EIO }
	defer restoreCredentialSeams()
	err := (gateCredentials{state}).write(testCredential())
	if !errors.Is(err, unix.EIO) || strings.Count(err.Error(), unix.EIO.Error()) != 2 {
		t.Fatalf("write: %v", err)
	}
}

func TestACredentialAlreadyGoneWhenItIsRemovedAfterAFailedSyncIsNotAFailureOfTheRemoval(t *testing.T) {
	state, _ := stateDir(t)
	calls := 0
	syncDirectory = func(int) error {
		calls++
		if calls == 1 {
			return unix.EIO
		}
		return nil
	}
	unlinkCredential = func(int) error { return unix.ENOENT }
	defer restoreCredentialSeams()
	err := (gateCredentials{state}).write(testCredential())
	if !errors.Is(err, unix.EIO) || errors.Is(err, unix.ENOENT) || strings.Count(err.Error(), unix.EIO.Error()) != 1 || calls != 2 {
		t.Fatalf("write: %v after %d syncs", err, calls)
	}
}

func TestGateCredentialWriteFailureLeavesNothing(t *testing.T) {
	dir := t.TempDir()
	state, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = state.Close() }()
	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := (gateCredentials{state}).write(testCredential()); err == nil {
		t.Fatal("wrote into a removed directory")
	}
}

func TestAStatErrorIsNeverReadAsAnAbsentCredential(t *testing.T) {
	state, _ := stateDir(t)
	if err := state.Close(); err != nil {
		t.Fatal(err)
	}
	if exists, err := (gateCredentials{state}).exists(); err == nil || exists {
		t.Fatalf("a descriptor that cannot be read was taken as absent: %v %v", exists, err)
	}
}

func TestTheLockIsHeldFromTheCheckThroughTheSave(t *testing.T) {
	withoutPairLockWait(t)
	state, dir := stateDir(t)
	other, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close() }()
	inServer, release, done := make(chan struct{}), make(chan struct{}), make(chan pairStatus)
	go func() {
		status, _ := redeemAndKeep(t.Context(), gateCredentials{state}, testPairRequest(), func(context.Context, pairRequest) (pairedNode, error) {
			close(inServer)
			<-release
			return pairedNode{credential: testCredential(), phrase: "amber moon river", account: testAccount}, nil
		})
		done <- status
	}()
	<-inServer
	secondCalled := false
	status, _ := redeemAndKeep(t.Context(), gateCredentials{other}, testPairRequest(), func(context.Context, pairRequest) (pairedNode, error) {
		secondCalled = true
		return pairedNode{}, errors.New("x")
	})
	close(release)
	if first := <-done; first != pairPaired {
		t.Fatalf("first: %d", first)
	}
	if status != pairBusy || secondCalled {
		t.Fatalf("a second redemption ran while the first held the server's answer: status %d, redeemed %v", status, secondCalled)
	}
}

func TestTheLockFileIsNeverVisibleWithAModeTheNextRequestCannotOpen(t *testing.T) {
	state, dir := stateDir(t)
	old := unix.Umask(0777)
	defer unix.Umask(old)
	lockPath := filepath.Join(dir, gatePairLockName)
	chmodLock = func(int, uint32) error { return unix.EIO }
	defer func() { chmodLock = unix.Fchmod }()
	if _, err := (gateCredentials{state}).lock(); !errors.Is(err, unix.EIO) {
		t.Fatalf("lock: %v", err)
	}
	if _, err := os.Lstat(lockPath); err == nil {
		t.Fatal("a lock file that was never made usable is left under its name")
	}
	chmodLock = unix.Fchmod
	unlock, err := (gateCredentials{state}).lock()
	if err != nil {
		t.Fatalf("the retry after an interrupted creation: %v", err)
	}
	unlock()
	var st unix.Stat_t
	if err := unix.Stat(lockPath, &st); err != nil || st.Mode&07777 != 0600 {
		t.Fatalf("lock file %v %o", err, st.Mode)
	}
	again, err := (gateCredentials{state}).lock()
	if err != nil {
		t.Fatalf("second lock: %v", err)
	}
	again()
}

func TestTheLockIsStillHeldWhileTheCredentialFileIsBeingSaved(t *testing.T) {
	withoutPairLockWait(t)
	state, dir := stateDir(t)
	other, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close() }()
	duringSave := pairStatus(255)
	secondRedeemed := false
	syncFile = func(f *os.File) error {
		duringSave, _ = redeemAndKeep(t.Context(), gateCredentials{other}, testPairRequest(), func(context.Context, pairRequest) (pairedNode, error) {
			secondRedeemed = true
			return pairedNode{}, errors.New("x")
		})
		return f.Sync()
	}
	defer func() { syncFile = func(f *os.File) error { return f.Sync() } }()
	status, _ := redeemAndKeep(t.Context(), gateCredentials{state}, testPairRequest(), func(context.Context, pairRequest) (pairedNode, error) {
		return pairedNode{credential: testCredential(), phrase: "amber moon river", account: testAccount}, nil
	})
	if status != pairPaired {
		t.Fatalf("first: %d", status)
	}
	if duringSave != pairBusy || secondRedeemed {
		t.Fatalf("a second redemption ran during the first one's save: status %d, redeemed %v", duringSave, secondRedeemed)
	}
}

func TestACredentialWhoseFileCannotBeSyncedIsNotKeptAndLeavesNoTemporaryFile(t *testing.T) {
	state, dir := stateDir(t)
	syncFile = func(*os.File) error { return unix.EIO }
	defer func() { syncFile = func(f *os.File) error { return f.Sync() } }()
	if err := (gateCredentials{state}).write(testCredential()); !errors.Is(err, unix.EIO) {
		t.Fatalf("write: %v", err)
	}
	if got := entries(t, dir); len(got) != 0 {
		t.Fatalf("left behind: %v", got)
	}
}

func TestTwoRequestsMakingTheFirstLockAtOnceLeaveOneBusyAndNoneFailed(t *testing.T) {
	withoutPairLockWait(t)
	_, dir := stateDir(t)
	var arrived sync.WaitGroup
	arrived.Add(2)
	chmodLock = func(fd int, mode uint32) error {
		arrived.Done()
		arrived.Wait()
		return unix.Fchmod(fd, mode)
	}
	defer func() { chmodLock = unix.Fchmod }()
	release := make(chan struct{})
	results := make(chan pairStatus, 2)
	for range 2 {
		state, err := os.Open(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = state.Close() }()
		go func() {
			status, _ := redeemAndKeep(t.Context(), gateCredentials{state}, testPairRequest(), func(context.Context, pairRequest) (pairedNode, error) {
				<-release
				return pairedNode{credential: testCredential(), phrase: "amber moon river", account: testAccount}, nil
			})
			results <- status
		}()
	}
	loser := <-results
	close(release)
	winner := <-results
	if loser != pairBusy || winner != pairPaired {
		t.Fatalf("the request that lost the creation of the lock: %d, the one that won: %d", loser, winner)
	}
}
