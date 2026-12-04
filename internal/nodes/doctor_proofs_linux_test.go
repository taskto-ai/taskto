package nodes

import (
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

type countingReader struct{ read int64 }

func (c *countingReader) Read(p []byte) (int, error) {
	if c.read >= 1<<20 {
		return 0, io.EOF
	}
	n := min(int64(len(p)), 1<<20-c.read)
	for i := range p[:n] {
		p[i] = 'x'
	}
	c.read += n
	return int(n), nil
}

func afterThenFail(text string) io.Reader {
	return io.MultiReader(strings.NewReader(text), doctorFailingReader{})
}

func TestTheCredentialIsCheckedUnderTheGateAccountsDirectoryAndRootsDirectoriesAbove(t *testing.T) {
	dir := t.TempDir()
	var own unix.Stat_t
	if err := unix.Stat(dir, &own); err != nil {
		t.Fatal(err)
	}
	m := supervisorMetadata{GateUID: own.Uid, GateGID: own.Gid}
	state := filepath.Join(dir, "state")
	if err := os.Mkdir(state, 0700); err != nil {
		t.Fatal(err)
	}
	credential := filepath.Join(state, gateCredentialName)
	if err := os.WriteFile(credential, []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	var asked []string
	record := func(path string) error {
		asked = append(asked, path)
		return nil
	}
	if err := checkGateStateEntryWith(credential, m, unix.S_IFREG, 0600, record); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 || asked[0] != state {
		t.Fatalf("the root's-directories check was asked about %q, and the gate's own directory is not root's", asked)
	}
	for _, above := range rootAncestors(asked[0]) {
		if above == state {
			t.Fatal("the gate account's directory is among those that must be root's")
		}
	}
	if err := os.Chmod(state, 0750); err != nil {
		t.Fatal(err)
	}
	if err := checkGateStateEntryWith(credential, m, unix.S_IFREG, 0600, record); !errors.Is(err, errDoctorState) {
		t.Fatalf("a credential in a directory that is not private: %v", err)
	}
	if err := os.Chmod(state, 0700); err != nil {
		t.Fatal(err)
	}
	other := supervisorMetadata{GateUID: own.Uid + 1, GateGID: own.Gid}
	if err := checkGateStateEntryWith(credential, other, unix.S_IFREG, 0600, record); !errors.Is(err, errDoctorState) {
		t.Fatalf("a credential in a directory of another owner: %v", err)
	}
}

func TestTheGateStateIsCheckedWithoutOpeningOrReadingAnything(t *testing.T) {
	dir := t.TempDir()
	var own unix.Stat_t
	if err := unix.Stat(dir, &own); err != nil {
		t.Fatal(err)
	}
	m := supervisorMetadata{GateUID: own.Uid, GateGID: own.Gid}
	state := filepath.Join(dir, "state")
	if err := os.Mkdir(state, 0700); err != nil {
		t.Fatal(err)
	}
	credential := filepath.Join(state, gateCredentialName)
	if err := os.WriteFile(credential, []byte("not a record at all"), 0600); err != nil {
		t.Fatal(err)
	}
	watch, err := unix.InotifyInit1(unix.IN_NONBLOCK | unix.IN_CLOEXEC)
	if err != nil {
		t.Skipf("no inotify: %v", err)
	}
	defer func() { _ = unix.Close(watch) }()
	for _, path := range []string{state, credential} {
		if _, err := unix.InotifyAddWatch(watch, path, unix.IN_OPEN|unix.IN_ACCESS|unix.IN_CLOSE_NOWRITE|unix.IN_CLOSE_WRITE); err != nil {
			t.Skipf("cannot watch: %v", err)
		}
	}
	ok := func(string) error { return nil }
	if err := checkGateStateEntryWith(state, m, unix.S_IFDIR, 0700, ok); err != nil {
		t.Fatal(err)
	}
	if err := checkGateStateEntryWith(credential, m, unix.S_IFREG, 0600, ok); err != nil {
		t.Fatal(err)
	}
	var events [4096]byte
	if n, err := unix.Read(watch, events[:]); n > 0 || !errors.Is(err, unix.EAGAIN) {
		t.Fatalf("the check opened or read an entry of the gate's state: %d bytes, %v", n, err)
	}
}

func TestAnInstalledFileIsOpenedOnlyAfterItsDirectoriesAreChecked(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	refused := errors.New("ancestors refused")
	if file, err := openRootFileWith(path, func(string) error { return refused }); !errors.Is(err, refused) {
		if file != nil {
			_ = file.Close()
		}
		t.Fatalf("a file under unchecked directories was opened: %v", err)
	}
}

func TestAnInstalledFileThatBlocksOnOpenIsRefusedAtOnce(t *testing.T) {
	fifo := filepath.Join(t.TempDir(), "fifo")
	if err := unix.Mkfifo(fifo, 0644); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		file, err := openRootFileWith(fifo, func(string) error { return nil })
		if file != nil {
			_ = file.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a named pipe passed as an installed file")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("opening a named pipe blocked")
	}
}

func TestADirectoryAboveAnInstalledPathMustBeADirectoryNobodyElseCanWrite(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root to make directories that are root's")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := checkRootDirectories(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0757); err != nil {
		t.Fatal(err)
	}
	if err := checkRootDirectories(dir); err == nil {
		t.Fatal("a directory others can write passed")
	}
	file := filepath.Join(t.TempDir(), "plain")
	if err := os.WriteFile(file, []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := checkRootDirectories(file); err == nil {
		t.Fatal("a regular file passed as a directory")
	}
}

func TestTheInstalledUnitIsReadOnlyOneByteBeyondItsLengthAndAReadErrorFails(t *testing.T) {
	counter := &countingReader{}
	if err := unitMatches(counter); !errors.Is(err, errDoctorUnit) {
		t.Fatalf("%v", err)
	}
	if counter.read > int64(len(nodeUnit))+1 {
		t.Fatalf("read %d bytes of a file longer than the unit", counter.read)
	}
	if err := unitMatches(afterThenFail(nodeUnit)); err == nil {
		t.Fatal("a unit that failed to read after a matching start passed")
	}
}

func TestTheInstalledProgramIsNotTrustedWhenEitherSideFailsToReadAfterAMatchingStart(t *testing.T) {
	if err := sameContent(afterThenFail("one"), strings.NewReader("one")); err == nil {
		t.Fatal("an installed program that failed to read passed")
	}
	if err := sameContent(strings.NewReader("one"), afterThenFail("one")); err == nil {
		t.Fatal("a running program that failed to read passed")
	}
}

func TestAServiceFileWithADropInAnywhereOnSystemdsPathIsRefused(t *testing.T) {
	clean, dirty := t.TempDir(), t.TempDir()
	if err := noUnitDropIns(clean, filepath.Join(clean, "absent")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dirty, nodeUnitName+".d"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := noUnitDropIns(clean, dirty); !errors.Is(err, errDoctorUnit) {
		t.Fatalf("a drop-in directory passed: %v", err)
	}
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, nodeUnitName+".d"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := noUnitDropIns(other); !errors.Is(err, errDoctorUnit) {
		t.Fatalf("an entry of that name passed: %v", err)
	}
	want := []string{
		"/etc/systemd/system.control", "/run/systemd/system.control", "/run/systemd/transient",
		"/run/systemd/generator.early", "/etc/systemd/system", "/run/systemd/system",
		"/run/systemd/generator", "/usr/local/lib/systemd/system", "/usr/lib/systemd/system",
		"/lib/systemd/system", "/run/systemd/generator.late", "/etc/systemd/system.attached",
		"/run/systemd/system.attached",
	}
	if !slices.Equal(unitSearchDirs, want) {
		t.Errorf("the directories searched for a drop-in are %v", unitSearchDirs)
	}
	loop := filepath.Join(t.TempDir(), "loop")
	if err := os.Symlink(loop, loop); err != nil {
		t.Fatal(err)
	}
	if err := noUnitDropIns(loop); !errors.Is(err, errDoctorUnit) {
		t.Fatalf("a directory that cannot be looked into passed as clean: %v", err)
	}
}

func TestSystemdIsOnlyWhatRunsAsTheFirstProcess(t *testing.T) {
	comm := filepath.Join(t.TempDir(), "comm")
	for text, want := range map[string]bool{"systemd\n": true, "dash\n": false, "": false, "systemd-x\n": false} {
		if err := os.WriteFile(comm, []byte(text), 0644); err != nil {
			t.Fatal(err)
		}
		if got := initIsSystemd(comm); got != want {
			t.Errorf("%q: %v", text, got)
		}
	}
	if initIsSystemd(filepath.Join(t.TempDir(), "absent")) {
		t.Fatal("a missing file passed")
	}
}

func TestTheSupervisorMustCloseAConnectionItHasAcceptedToBeSaidToAnswer(t *testing.T) {
	socket := filepath.Join(shortDir(t), "c")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	if supervisorReplies(socket) {
		t.Fatal("a listener that never accepted was said to answer")
	}
	var submitted atomic.Int32
	go servePairControl(t.Context(), listener, ownUID(t), func([]byte) (pairStatus, string) {
		submitted.Add(1)
		return pairFailed, ""
	})
	if !supervisorReplies(socket) || submitted.Load() != 0 {
		t.Fatalf("a serving supervisor was said not to answer, or a request reached it: %d", submitted.Load())
	}
	if supervisorReplies(filepath.Join(shortDir(t), "none")) {
		t.Fatal("a missing socket was said to answer")
	}
}

func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "c")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestTheAdviceForAnInstalledComputerNamesTheStepsThatWork(t *testing.T) {
	for _, want := range []string{"sudo taskto node install", "sudo taskto node uninstall", "the two commands it prints", "pair again"} {
		if !strings.Contains(doctorInstall, want) {
			t.Errorf("the repair advice lacks %q", want)
		}
	}
	if !strings.Contains(doctorEnable, "systemctl enable --now taskto-node") {
		t.Errorf("%q", doctorEnable)
	}
}

func TestTheInstalledUnitIsRefusedWhenADropInExistsAndAcceptedWhenNoneDoes(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("needs root to make a file that is root's")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, nodeUnitName)
	if err := os.WriteFile(path, []byte(nodeUnit), 0644); err != nil {
		t.Fatal(err)
	}
	ok := func(string) error { return nil }
	clean := t.TempDir()
	if err := checkInstalledUnitAt(path, ok, []string{clean}); err != nil {
		t.Fatal(err)
	}
	dirty := t.TempDir()
	if err := os.Mkdir(filepath.Join(dirty, nodeUnitName+".d"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := checkInstalledUnitAt(path, ok, []string{clean, dirty}); !errors.Is(err, errDoctorUnit) {
		t.Fatalf("a unit with a drop-in passed: %v", err)
	}
}

func ownUID(t *testing.T) uint32 {
	t.Helper()
	var st unix.Stat_t
	if err := unix.Stat(t.TempDir(), &st); err != nil {
		t.Fatal(err)
	}
	return st.Uid
}
