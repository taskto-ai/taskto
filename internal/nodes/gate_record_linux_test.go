package nodes

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

func unprivilegedState(t *testing.T) (*os.File, string, uint32, uint32) {
	t.Helper()
	uid, gid := testIdentity()
	if uid == 0 || gid == 0 {
		t.Skip("fixture requires an unprivileged identity")
	}
	groups, err := unix.Getgroups()
	if err != nil || len(groups) != 0 {
		t.Skip("fixture requires no supplementary groups")
	}
	state, dir := stateDir(t)
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	return state, dir, uid, gid
}

func writeRecordFile(t *testing.T, dir, data string, mode os.FileMode) {
	t.Helper()
	path := filepath.Join(dir, gateCredentialName)
	if err := os.WriteFile(path, []byte(data), mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func TestAnAbsentRecordIsUnpairedAndAnyOtherUnusableOneIsUnknown(t *testing.T) {
	good := gateRecord{credential: testCredential(), server: "https://taskto.example", account: testAccount}
	for name, tc := range map[string]struct {
		prepare func(t *testing.T, dir string)
		want    recordState
	}{
		"absent": {func(*testing.T, string) {}, recordUnpaired},
		"valid":  {func(t *testing.T, dir string) { writeRecordFile(t, dir, good.encode(), 0600) }, recordPaired},
		"empty":  {func(t *testing.T, dir string) { writeRecordFile(t, dir, "", 0600) }, recordUnknown},
		"the legacy credential alone": {func(t *testing.T, dir string) {
			writeRecordFile(t, dir, testCredential(), 0600)
		}, recordUnknown},
		"one line":   {func(t *testing.T, dir string) { writeRecordFile(t, dir, testCredential()+"\n", 0600) }, recordUnknown},
		"three line": {func(t *testing.T, dir string) { writeRecordFile(t, dir, good.encode()+"x\n", 0600) }, recordUnknown},
		"bad address": {func(t *testing.T, dir string) {
			writeRecordFile(t, dir, testCredential()+"\nhttp://taskto.example\n", 0600)
		}, recordUnknown},
		"wrong mode": {func(t *testing.T, dir string) { writeRecordFile(t, dir, good.encode(), 0644) }, recordUnknown},
		"a second link": {func(t *testing.T, dir string) {
			writeRecordFile(t, dir, good.encode(), 0600)
			if err := os.Link(filepath.Join(dir, gateCredentialName), filepath.Join(dir, "other")); err != nil {
				t.Fatal(err)
			}
		}, recordUnknown},
		"a symbolic link": {func(t *testing.T, dir string) {
			writeRecordFile(t, dir, good.encode(), 0600)
			if err := os.Rename(filepath.Join(dir, gateCredentialName), filepath.Join(dir, "target")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("target", filepath.Join(dir, gateCredentialName)); err != nil {
				t.Fatal(err)
			}
		}, recordUnknown},
		"a directory": {func(t *testing.T, dir string) {
			if err := os.Mkdir(filepath.Join(dir, gateCredentialName), 0700); err != nil {
				t.Fatal(err)
			}
		}, recordUnknown},
	} {
		t.Run(name, func(t *testing.T) {
			state, dir, uid, gid := unprivilegedState(t)
			tc.prepare(t, dir)
			record, got := readGateRecord(state, uid, gid)
			if got != tc.want || (got == recordPaired) != (record == good) {
				t.Fatalf("state %d, record %+v", got, record)
			}
		})
	}
}

func TestTheRecordIsReadOnlyUnderThePairingLock(t *testing.T) {
	state, dir, uid, gid := unprivilegedState(t)
	good := gateRecord{credential: testCredential(), server: "https://taskto.example", account: testAccount}
	writeRecordFile(t, dir, good.encode(), 0600)
	other, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close() }()
	unlock, err := gateCredentials{other}.lock()
	if err != nil {
		t.Fatal(err)
	}
	if record, got := readGateRecord(state, uid, gid); got != recordBusy || record != (gateRecord{}) {
		t.Fatalf("a record was read while the pairing lock was held: state %d, %+v", got, record)
	}
	unlock()
	if _, got := readGateRecord(state, uid, gid); got != recordPaired {
		t.Fatalf("state %d after the lock was released", got)
	}
}

func TestAWriterWhoseDirectorySyncFailsIsNeverSeenByTheReader(t *testing.T) {
	state, dir, uid, gid := unprivilegedState(t)
	other, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close() }()
	defer restoreCredentialSeams()
	entered, release := make(chan struct{}), make(chan struct{})
	syncs := 0
	syncDirectory = func(fd int) error {
		syncs++
		if syncs == 1 {
			close(entered)
			<-release
			return unix.EIO
		}
		return nil
	}
	done := make(chan pairStatus, 1)
	go func() {
		status, _ := redeemAndKeep(context.Background(), gateCredentials{other}, testPairRequest(), func(context.Context, pairRequest) (pairedNode, error) {
			return pairedNode{credential: testCredential(), phrase: "amber moon river", account: testAccount}, nil
		})
		done <- status
	}()
	<-entered
	if _, err := os.Stat(filepath.Join(dir, gateCredentialName)); err != nil {
		t.Fatalf("the record is not on disk while the writer waits: %v", err)
	}
	if record, got := readGateRecord(state, uid, gid); got != recordBusy || record != (gateRecord{}) {
		t.Fatalf("the reader saw a record whose directory sync had not completed: state %d, %+v", got, record)
	}
	close(release)
	if status := <-done; status != pairFailed {
		t.Fatalf("status %d", status)
	}
	if _, got := readGateRecord(state, uid, gid); got != recordUnpaired {
		t.Fatalf("state %d after the writer retracted the record", got)
	}
}

func TestARecordWhoseDirectoryEntryWasNeverSyncedIsNotUsedByTheNextGate(t *testing.T) {
	state, dir, uid, gid := unprivilegedState(t)
	other, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = other.Close() }()
	defer restoreCredentialSeams()
	syncDirectory = func(int) error { return unix.EIO }
	unlinkCredential = func(int) error { return unix.EIO }
	status, _ := redeemAndKeep(context.Background(), gateCredentials{other}, testPairRequest(), func(context.Context, pairRequest) (pairedNode, error) {
		return pairedNode{credential: testCredential(), phrase: "amber moon river", account: testAccount}, nil
	})
	if status != pairFailed {
		t.Fatalf("status %d", status)
	}
	if _, err := os.Stat(filepath.Join(dir, gateCredentialName)); err != nil {
		t.Fatalf("the record did not survive the writer's end: %v", err)
	}
	if record, got := readGateRecord(state, uid, gid); got != recordBusy || record != (gateRecord{}) {
		t.Fatalf("a restarted gate used a record whose directory entry was never synced: state %d, %+v", got, record)
	}
	syncDirectory = unix.Fsync
	if _, got := readGateRecord(state, uid, gid); got != recordPaired {
		t.Fatalf("state %d once the directory could be synced", got)
	}
}
