package nodes

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func stateDir(t *testing.T) (*os.File, string) {
	t.Helper()
	dir := t.TempDir()
	state, err := os.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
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

func TestACredentialWhoseDirectoryCannotBeSyncedIsRemoved(t *testing.T) {
	state, dir := stateDir(t)
	synced := -1
	syncDirectory = func(fd int) error {
		synced = fd
		return unix.EIO
	}
	defer func() { syncDirectory = unix.Fsync }()
	if err := (gateCredentials{state}).write(testCredential()); !errors.Is(err, unix.EIO) {
		t.Fatalf("write: %v", err)
	}
	if synced < 0 || synced == int(state.Fd()) {
		t.Fatalf("the directory was synced through descriptor %d, which is the opener's own", synced)
	}
	if got := entries(t, dir); len(got) != 0 {
		t.Fatalf("a credential that was not made durable was kept: %v", got)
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
