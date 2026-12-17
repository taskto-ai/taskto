package nodes

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

const (
	ciAccountPrefix = "_taskto-ci-"
	ciWorkRoot      = "/Library/Application Support"
)

func requirePrivileged(t *testing.T) {
	t.Helper()
	if os.Getenv("TASKTO_MACOS_PRIVILEGED") != "1" {
		t.Skip("needs the privileged macOS job")
	}
	if os.Geteuid() != 0 {
		t.Fatal("TASKTO_MACOS_PRIVILEGED is set but the test is not root")
	}
}

func removeCIDirectory(t *testing.T, dir string) {
	t.Helper()
	if err := os.RemoveAll(dir); err != nil {
		t.Errorf("remove %s: %v", dir, err)
	}
}

func dscl(t *testing.T, args ...string) {
	t.Helper()
	if out, err := exec.Command("/usr/bin/dscl", append([]string{"."}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("dscl %v: %v %s", args, err, out)
	}
}

func createCIRecord(t *testing.T, record string) {
	t.Helper()
	out, err := exec.Command("/usr/bin/dscl", ".", "-create", record).CombinedOutput()
	if err != nil {
		if exec.Command("/usr/bin/dscl", ".", "-read", record).Run() == nil {
			trackCIRecord(t, record)
		}
		t.Fatalf("dscl -create %s: %v %s", record, err, out)
	}
	trackCIRecord(t, record)
}

func trackCIRecord(t *testing.T, record string) {
	t.Helper()
	t.Cleanup(func() {
		if out, err := exec.Command("/usr/bin/dscl", ".", "-delete", record).CombinedOutput(); err != nil {
			t.Errorf("dscl -delete %s: %v %s", record, err, out)
		}
	})
}

func createCIAccount(t *testing.T, label string, id int) string {
	t.Helper()
	name := ciAccountPrefix + label
	if exec.Command("/usr/bin/dscl", ".", "-read", "/Users/"+name).Run() == nil || exec.Command("/usr/bin/dscl", ".", "-read", "/Groups/"+name).Run() == nil {
		t.Fatalf("%s already exists", name)
	}
	value := strconv.Itoa(id)
	createCIRecord(t, "/Groups/"+name)
	dscl(t, "-create", "/Groups/"+name, "PrimaryGroupID", value)
	createCIRecord(t, "/Users/"+name)
	dscl(t, "-create", "/Users/"+name, "UniqueID", value)
	dscl(t, "-create", "/Users/"+name, "PrimaryGroupID", value)
	dscl(t, "-create", "/Users/"+name, "UserShell", "/usr/bin/false")
	dscl(t, "-create", "/Users/"+name, "NFSHomeDirectory", "/var/empty")
	dscl(t, "-create", "/Users/"+name, "Password", "*")
	return name
}

type dropFixture struct {
	binary   string
	home     string
	dropbox  string
	state    string
	marker   string
	gateID   int
	personID int
}

func usedDirectoryIDs(t *testing.T, kind, attribute string) map[int]bool {
	t.Helper()
	out, err := exec.Command("/usr/bin/dscl", ".", "-list", kind, attribute).Output()
	if err != nil {
		t.Fatalf("dscl list %s: %v", kind, err)
	}
	used := map[int]bool{}
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) == 2 {
			if id, err := strconv.Atoi(fields[1]); err == nil {
				used[id] = true
			}
		}
	}
	return used
}

func freeDirectoryIDs(t *testing.T, count int) []int {
	t.Helper()
	users, groups := usedDirectoryIDs(t, "/Users", "UniqueID"), usedDirectoryIDs(t, "/Groups", "PrimaryGroupID")
	var free []int
	for id := 399; id >= 300 && len(free) < count; id-- {
		if !users[id] && !groups[id] {
			free = append(free, id)
		}
	}
	if len(free) < count {
		t.Fatal("no free ids from 399 down to 300")
	}
	return free
}

func childIDs() (uint32, uint32) {
	var gate, person uint32
	_, _ = fmt.Sscanf(os.Getenv("TASKTO_GATE_IDS"), "%d,%d", &gate, &person)
	return gate, person
}

func newDropFixture(t *testing.T) dropFixture {
	t.Helper()
	ids := freeDirectoryIDs(t, 2)
	gateID, personID := ids[0], ids[1]
	createCIAccount(t, "gate", gateID)
	createCIAccount(t, "person", personID)
	dir, err := os.MkdirTemp(ciWorkRoot, ciAccountPrefix+"drop-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { removeCIDirectory(t, dir) })
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(dir, "home")
	if err := os.Mkdir(home, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(home, personID, personID); err != nil {
		t.Fatal(err)
	}
	dropbox := filepath.Join(home, "dropbox")
	if err := os.Mkdir(dropbox, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dropbox, 0777); err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(dir, "state")
	if err := os.Mkdir(state, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(state, gateID, gateID); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(home, "marker")
	if err := os.WriteFile(marker, []byte("private"), 0644); err != nil {
		t.Fatal(err)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	source, err := os.Open(self)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = source.Close() }()
	binary := filepath.Join(dir, "nodes.test")
	copied, err := os.OpenFile(binary, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0755)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(copied, source); err != nil {
		t.Fatal(err)
	}
	if err := copied.Close(); err != nil {
		t.Fatal(err)
	}
	return dropFixture{binary: binary, home: home, dropbox: dropbox, state: state, marker: marker, gateID: gateID, personID: personID}
}

func bootstrapChild() {
	home := os.Getenv("TASKTO_GATE_HOME")
	gate, person := childIDs()
	metadata := supervisorMetadata{gate, gate, person, person, home}
	if os.Getenv("TASKTO_GATE_SKEW") == "1" {
		setGateGID = func(gid int) error { return syscall.Setgid(gid + 1) }
	}
	err := bootstrapGateWith(metadata, testPID(os.Getppid()), os.Getenv("TASKTO_GATE_PROGRAM"), []string{"-test.run=^TestGateChildProcess$"}, func(path string, argv, env []string) error {
		fmt.Println("exec-reached")
		return unix.Exec(path, argv, append(env, "TASKTO_GATE_CHILD=after", "TASKTO_GATE_HOME="+home, "TASKTO_GATE_DROPBOX="+os.Getenv("TASKTO_GATE_DROPBOX"), "TASKTO_GATE_STATE="+os.Getenv("TASKTO_GATE_STATE"), "TASKTO_GATE_IDS="+os.Getenv("TASKTO_GATE_IDS")))
	})
	fmt.Println("bootstrap-error", err)
}

func afterDropChild() {
	gate, _ := childIDs()
	fmt.Println("inherited", inheritedDescriptors(64))
	ids, err := readProcessIDs(os.Getpid())
	fmt.Println("ids", ids.ruid, ids.euid, ids.suid, ids.rgid, ids.svgid, unix.Getegid(), onlyGroup(ids.groups, gate), err)
	fmt.Println("seteuid-root", unix.Seteuid(0))
	fmt.Println("setuid-root", unix.Setuid(0))
	file, metadata, err := verifiedGateSocket()
	fmt.Println("verified", err, metadata.GateUID, metadata.NodePID)
	if file != nil {
		_ = file.Close()
	}
	_, metadataErr := unix.FcntlInt(gateMetadataFD, unix.F_GETFD, 0)
	fmt.Println("metadata-descriptor", metadataErr)
	_, readErr := os.ReadFile(filepath.Join(os.Getenv("TASKTO_GATE_HOME"), "marker"))
	fmt.Println("read-home", readErr)
	writeDropbox := os.WriteFile(filepath.Join(os.Getenv("TASKTO_GATE_DROPBOX"), "written"), []byte("x"), 0644)
	fmt.Println("write-dropbox", writeDropbox)
	writeState := os.WriteFile(filepath.Join(os.Getenv("TASKTO_GATE_STATE"), "written"), []byte("x"), 0644)
	fmt.Println("write-state", writeState)
	_, listErr := os.ReadDir("/Users")
	fmt.Println("read-users", listErr)
	request, reply, claimErr := claimGatePairPipes()
	fmt.Println("claim", claimErr)
	if claimErr == nil {
		got, _ := io.ReadAll(request)
		_, _ = reply.Write([]byte("pong:" + string(got)))
		_ = reply.Close()
	}
}

type dropRun struct {
	out       string
	replyRead *os.File
}

func runDrop(t *testing.T, fix dropFixture, files func(socket, other, requestRead, replyWrite *os.File) []*os.File, env ...string) dropRun {
	t.Helper()
	socket, other := testSocketPair(t)
	requestRead, requestWrite := testPipe(t)
	replyRead, replyWrite := testPipe(t)
	extra, _ := testPipe(t)
	all := files(socket, other, requestRead, replyWrite)
	all = append(all, extra)
	if _, err := requestWrite.WriteString("ping"); err != nil {
		t.Fatal(err)
	}
	_ = requestWrite.Close()
	env = append(env, "TASKTO_GATE_HOME="+fix.home, "TASKTO_GATE_DROPBOX="+fix.dropbox, "TASKTO_GATE_STATE="+fix.state, "TASKTO_GATE_PROGRAM="+fix.binary, fmt.Sprintf("TASKTO_GATE_IDS=%d,%d", fix.gateID, fix.personID))
	out := runGateChildAt(t, fix.binary, "bootstrap", all, env...)
	_ = replyWrite.Close()
	return dropRun{out: out, replyRead: replyRead}
}

func standardFiles(socket, _, requestRead, replyWrite *os.File) []*os.File {
	return []*os.File{socket, socket, requestRead, replyWrite}
}

func TestPrivilegedGateDropsToTheCreatedAccountAndLeavesOnlyItsDescriptors(t *testing.T) {
	requirePrivileged(t)
	fix := newDropFixture(t)
	run := runDrop(t, fix, standardFiles)
	for _, want := range []string{
		"exec-reached",
		"inherited 0 1 2 3 4 5 6\n",
		fmt.Sprintf("ids %[1]d %[1]d %[1]d %[1]d %[1]d %[1]d true <nil>", fix.gateID),
		"seteuid-root operation not permitted",
		"setuid-root operation not permitted",
		fmt.Sprintf("verified <nil> %d", fix.gateID),
		"metadata-descriptor bad file descriptor",
		"read-home open " + fix.marker + ": operation not permitted",
		"read-users open /Users: operation not permitted",
		"write-dropbox open " + filepath.Join(fix.dropbox, "written") + ": operation not permitted",
		"write-state <nil>",
		"claim <nil>",
	} {
		if !strings.Contains(run.out, want) {
			t.Errorf("missing %q in:\n%s", want, run.out)
		}
	}
	reply, err := io.ReadAll(run.replyRead)
	if err != nil || string(reply) != "pong:ping" {
		t.Fatalf("the pairing request and reply did not cross: %q %v", reply, err)
	}
	if _, err := os.Stat(filepath.Join(fix.dropbox, "written")); err == nil {
		t.Fatal("the gate wrote into a world-writable directory of the protected home")
	}
	if _, err := os.Stat(filepath.Join(fix.state, "written")); err != nil {
		t.Fatalf("the gate's own state directory took no write: %v", err)
	}
}

func TestPrivilegedGateDropLeavesNoFourthPipeOrOtherDescriptor(t *testing.T) {
	requirePrivileged(t)
	fix := newDropFixture(t)
	run := runDrop(t, fix, func(socket, other, requestRead, replyWrite *os.File) []*os.File {
		fourth, _ := testPipe(t)
		null := nullFile(t)
		return []*os.File{socket, socket, requestRead, replyWrite, fourth, null, other}
	})
	if !strings.Contains(run.out, "inherited 0 1 2 3 4 5 6\n") {
		t.Fatalf("descriptors survived the drop:\n%s", run.out)
	}
}

func TestPrivilegedGateRefusesASocketOrAMissingPipeInPlaceOfAPairingPipe(t *testing.T) {
	requirePrivileged(t)
	fix := newDropFixture(t)
	for name, files := range map[string]func(socket, other, requestRead, replyWrite *os.File) []*os.File{
		"a socket for the request pipe": func(socket, other, _, replyWrite *os.File) []*os.File {
			return []*os.File{socket, socket, other, replyWrite}
		},
		"a socket for the reply pipe": func(socket, other, requestRead, _ *os.File) []*os.File {
			return []*os.File{socket, socket, requestRead, other}
		},
		"no reply pipe": func(socket, _, requestRead, _ *os.File) []*os.File {
			return []*os.File{socket, socket, requestRead}
		},
	} {
		t.Run(name, func(t *testing.T) {
			run := runDrop(t, fix, files)
			if strings.Contains(run.out, "exec-reached") || !strings.Contains(run.out, "bootstrap-error invalid gate pairing descriptors") {
				t.Fatalf("got:\n%s", run.out)
			}
		})
	}
}

func TestPrivilegedGateRefusesAMetadataReservationThatIsNotTheSocket(t *testing.T) {
	requirePrivileged(t)
	fix := newDropFixture(t)
	run := runDrop(t, fix, func(socket, other, requestRead, replyWrite *os.File) []*os.File {
		return []*os.File{socket, other, requestRead, replyWrite}
	})
	if strings.Contains(run.out, "exec-reached") || !strings.Contains(run.out, "bootstrap-error invalid gate metadata reservation") {
		t.Fatalf("got:\n%s", run.out)
	}
}

func TestPrivilegedGateRefusesToExecWhenTheDroppedIdentityIsNotTheGates(t *testing.T) {
	requirePrivileged(t)
	fix := newDropFixture(t)
	run := runDrop(t, fix, standardFiles, "TASKTO_GATE_SKEW=1")
	if strings.Contains(run.out, "exec-reached") || !strings.Contains(run.out, "bootstrap-error gate identity verification failed") {
		t.Fatalf("got:\n%s", run.out)
	}
}

func TestPrivilegedGateRefusesAHomeThatIsNotTheirs(t *testing.T) {
	requirePrivileged(t)
	fix := newDropFixture(t)
	if err := os.Chown(fix.home, fix.gateID, fix.gateID); err != nil {
		t.Fatal(err)
	}
	run := runDrop(t, fix, standardFiles)
	if strings.Contains(run.out, "exec-reached") || !strings.Contains(run.out, "bootstrap-error invalid gate bootstrap home owner or type") {
		t.Fatalf("got:\n%s", run.out)
	}
}

func TestPrivilegedGateHomeSelection(t *testing.T) {
	requirePrivileged(t)
	dir, err := os.MkdirTemp(ciWorkRoot, ciAccountPrefix+"home-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { removeCIDirectory(t, dir) })
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(dir, "home")
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	fd, err := openGateHome(home, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = unix.Close(fd) }()
	if err := checkGateHome(home, fd); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(home, home+"-old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(home, 0700); err != nil {
		t.Fatal(err)
	}
	if err := checkGateHome(home, fd); err == nil {
		t.Fatal("accepted replaced home")
	}
	if err := os.Symlink(home, filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if linkFD, err := openGateHome(filepath.Join(dir, "link"), 0); err == nil {
		_ = unix.Close(linkFD)
		t.Fatal("accepted symlink")
	}
	if err := os.Chmod(dir, 0777); err != nil {
		t.Fatal(err)
	}
	if unsafeFD, err := openGateHome(home, 0); err == nil {
		_ = unix.Close(unsafeFD)
		t.Fatal("accepted writable ancestor")
	}
}
