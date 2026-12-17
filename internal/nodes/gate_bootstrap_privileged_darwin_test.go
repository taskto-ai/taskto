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
	ciGateID        = 395
	ciPersonID      = 396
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

func dscl(t *testing.T, args ...string) {
	t.Helper()
	if out, err := exec.Command("/usr/bin/dscl", append([]string{"."}, args...)...).CombinedOutput(); err != nil {
		t.Fatalf("dscl %v: %v %s", args, err, out)
	}
}

func createCIAccount(t *testing.T, label string, id int) string {
	t.Helper()
	name := ciAccountPrefix + label
	if exec.Command("/usr/bin/dscl", ".", "-read", "/Users/"+name).Run() == nil || exec.Command("/usr/bin/dscl", ".", "-read", "/Groups/"+name).Run() == nil {
		t.Fatalf("%s already exists", name)
	}
	t.Cleanup(func() {
		_ = exec.Command("/usr/bin/dscl", ".", "-delete", "/Users/"+name).Run()
		_ = exec.Command("/usr/bin/dscl", ".", "-delete", "/Groups/"+name).Run()
	})
	value := strconv.Itoa(id)
	dscl(t, "-create", "/Groups/"+name)
	dscl(t, "-create", "/Groups/"+name, "PrimaryGroupID", value)
	dscl(t, "-create", "/Users/"+name)
	dscl(t, "-create", "/Users/"+name, "UniqueID", value)
	dscl(t, "-create", "/Users/"+name, "PrimaryGroupID", value)
	dscl(t, "-create", "/Users/"+name, "UserShell", "/usr/bin/false")
	dscl(t, "-create", "/Users/"+name, "NFSHomeDirectory", "/var/empty")
	dscl(t, "-create", "/Users/"+name, "Password", "*")
	return name
}

type dropFixture struct {
	binary string
	home   string
	marker string
}

func newDropFixture(t *testing.T) dropFixture {
	t.Helper()
	createCIAccount(t, "gate", ciGateID)
	createCIAccount(t, "person", ciPersonID)
	dir, err := os.MkdirTemp(ciWorkRoot, ciAccountPrefix+"drop-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(dir, "home")
	if err := os.Mkdir(home, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chown(home, ciPersonID, ciPersonID); err != nil {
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
	return dropFixture{binary: binary, home: home, marker: marker}
}

func bootstrapChild() {
	home := os.Getenv("TASKTO_GATE_HOME")
	metadata := supervisorMetadata{ciGateID, ciGateID, ciPersonID, ciPersonID, home}
	if os.Getenv("TASKTO_GATE_SKEW") == "1" {
		setGateGID = func(gid int) error { return syscall.Setgid(gid + 1) }
	}
	err := bootstrapGateWith(metadata, testPID(os.Getppid()), os.Getenv("TASKTO_GATE_PROGRAM"), []string{"-test.run=^TestGateChildProcess$"}, func(path string, argv, env []string) error {
		fmt.Println("exec-reached")
		return unix.Exec(path, argv, append(env, "TASKTO_GATE_CHILD=after", "TASKTO_GATE_HOME="+home))
	})
	fmt.Println("bootstrap-error", err)
}

func afterDropChild() {
	fmt.Println("open", strings.Join(openGateDescriptors(64), " "))
	ids, err := readProcessIDs(os.Getpid())
	fmt.Println("ids", ids.ruid, ids.euid, ids.suid, ids.rgid, ids.svgid, unix.Getegid(), onlyGroup(ids.groups, ciGateID), err)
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
	env = append(env, "TASKTO_GATE_HOME="+fix.home, "TASKTO_GATE_PROGRAM="+fix.binary)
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
		"open 0:false 1:false 2:false 3:false 4:false 5:false 6:false",
		fmt.Sprintf("ids %d %d %d %d %d %d true <nil>", ciGateID, ciGateID, ciGateID, ciGateID, ciGateID, ciGateID),
		"seteuid-root operation not permitted",
		"setuid-root operation not permitted",
		"verified <nil> 395",
		"metadata-descriptor bad file descriptor",
		"read-home open " + fix.marker + ": operation not permitted",
		"read-users open /Users: operation not permitted",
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
}

func TestPrivilegedGateDropLeavesNoFourthPipeOrOtherDescriptor(t *testing.T) {
	requirePrivileged(t)
	fix := newDropFixture(t)
	run := runDrop(t, fix, func(socket, other, requestRead, replyWrite *os.File) []*os.File {
		fourth, _ := testPipe(t)
		null := nullFile(t)
		return []*os.File{socket, socket, requestRead, replyWrite, fourth, null, other}
	})
	if !strings.Contains(run.out, "open 0:false 1:false 2:false 3:false 4:false 5:false 6:false\n") {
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
	if err := os.Chown(fix.home, ciGateID, ciGateID); err != nil {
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
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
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
