package nodes

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

func runGateChildAt(t *testing.T, binary, mode string, files []*os.File, env ...string) string {
	t.Helper()
	cmd := exec.Command(binary, "-test.run=^TestGateChildProcess$")
	cmd.Env = append(append(os.Environ(), "TASKTO_GATE_CHILD="+mode), env...)
	cmd.ExtraFiles = files
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("child %s: %v\n%s", mode, err, out)
	}
	return string(out)
}

func runGateChild(t *testing.T, mode string, files []*os.File, env ...string) string {
	t.Helper()
	return runGateChildAt(t, os.Args[0], mode, files, env...)
}

func openGateDescriptors(limit int) []string {
	var open []string
	for fd := 0; fd < limit; fd++ {
		if flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); err == nil {
			open = append(open, fmt.Sprintf("%d:%t", fd, flags&unix.FD_CLOEXEC != 0))
		}
	}
	return open
}

func inheritedDescriptors(limit int) string {
	var inherited []string
	for fd := 0; fd < limit; fd++ {
		if flags, err := unix.FcntlInt(uintptr(fd), unix.F_GETFD, 0); err == nil && flags&unix.FD_CLOEXEC == 0 {
			inherited = append(inherited, strconv.Itoa(fd))
		}
	}
	return strings.Join(inherited, " ")
}

func TestGateChildProcess(t *testing.T) {
	switch os.Getenv("TASKTO_GATE_CHILD") {
	case "":
		return
	case "metadata-read":
		metadata, err := readGateMetadata()
		if err != nil {
			fmt.Println("refused", err)
			return
		}
		fmt.Println("accepted", metadata.GateUID, metadata.NodePID, metadata.NodeHome)
	case "metadata-roundtrip":
		want := gateMetadata{supervisorMetadata{395, 395, 396, 396, "/Users/person"}, 4242}
		if err := installGateMetadata(want); err != nil {
			fmt.Println("install-failed", err)
			return
		}
		got, err := readGateMetadata()
		_, again := readGateMetadata()
		fmt.Println("roundtrip", err == nil && got == want, "second-read-refused", again != nil)
	case "descriptors":
		if err := markGateDescriptorsCloseOnExec(); err != nil {
			fmt.Println("failed", err)
			return
		}
		fmt.Println("open", strings.Join(openGateDescriptors(16), " "))
	case "pair-pipes":
		fmt.Println("pair-pipes-error", checkGatePairPipes())
	case "bootstrap":
		bootstrapChild()
	case "after":
		afterDropChild()
	}
}

func testSocketPair(t *testing.T) (*os.File, *os.File) {
	t.Helper()
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	unix.CloseOnExec(pair[0])
	unix.CloseOnExec(pair[1])
	a, b := os.NewFile(uintptr(pair[0]), "gate"), os.NewFile(uintptr(pair[1]), "peer")
	t.Cleanup(func() { _ = a.Close(); _ = b.Close() })
	return a, b
}

func testPipe(t *testing.T) (*os.File, *os.File) {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close(); _ = w.Close() })
	return r, w
}

func TestGateMetadataCrossesAPipeAndIsReadOnce(t *testing.T) {
	socket, _ := testSocketPair(t)
	out := runGateChild(t, "metadata-roundtrip", []*os.File{socket, socket})
	if !strings.Contains(out, "roundtrip true second-read-refused true") {
		t.Fatalf("got %s", out)
	}
}

func TestGateRefusesAMetadataDescriptorThatIsNotAClosedPipeOfTheRightSize(t *testing.T) {
	valid, err := encodeGateMetadata(gateMetadata{supervisorMetadata{395, 395, 396, 396, "/Users/person"}, 4242})
	if err != nil {
		t.Fatal(err)
	}
	filled := func(data []byte, keepWriterOpen bool) *os.File {
		r, w := testPipe(t)
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
		if !keepWriterOpen {
			_ = w.Close()
		}
		return r
	}
	regular, err := os.CreateTemp(t.TempDir(), "metadata")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = regular.Close() })
	if _, err := regular.Write(valid); err != nil {
		t.Fatal(err)
	}
	if _, err := regular.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	socket, other := testSocketPair(t)
	_, writeEnd := testPipe(t)
	for name, tc := range map[string]struct {
		fd   *os.File
		want string
	}{
		"a closed pipe with the metadata": {filled(valid, false), "accepted 395 4242 /Users/person"},
		"a regular file":                  {regular, "refused"},
		"a socket":                        {other, "refused"},
		"the write end of a pipe":         {writeEnd, "refused"},
		"a pipe whose writer is open":     {filled(valid, true), "refused"},
		"an oversized closed pipe":        {filled(make([]byte, supervisorMetadataLimit+1), false), "refused"},
		"an empty closed pipe":            {filled(nil, false), "refused"},
		"a closed pipe of garbage":        {filled([]byte("garbage-garbage"), false), "refused"},
	} {
		t.Run(name, func(t *testing.T) {
			out := runGateChild(t, "metadata-read", []*os.File{socket, tc.fd})
			if !strings.Contains(out, tc.want) {
				t.Fatalf("got %s, want %s", out, tc.want)
			}
		})
	}
}

func TestGateMarksEveryDescriptorAboveTheSocketCloseOnExecExceptThePairingPipes(t *testing.T) {
	socket, _ := testSocketPair(t)
	requestRead, _ := testPipe(t)
	_, replyWrite := testPipe(t)
	fourth, _ := testPipe(t)
	null, err := os.Open("/dev/null")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = null.Close() })
	out := runGateChild(t, "descriptors", []*os.File{socket, socket, requestRead, replyWrite, fourth, null})
	want := "open 0:false 1:false 2:false 3:false 4:true 5:false 6:false 7:true 8:true"
	if !strings.Contains(out, want) {
		t.Fatalf("got %s, want %s", out, want)
	}
}

func TestGateRefusesPairingDescriptorsThatAreNotItsTwoPipes(t *testing.T) {
	socket, other := testSocketPair(t)
	requestRead, requestWrite := testPipe(t)
	replyRead, replyWrite := testPipe(t)
	for name, tc := range map[string]struct {
		files []*os.File
		want  string
	}{
		"the two pipes":                         {[]*os.File{socket, socket, requestRead, replyWrite}, "pair-pipes-error <nil>"},
		"a socket in place of the request pipe": {[]*os.File{socket, socket, other, replyWrite}, "invalid gate pairing descriptors"},
		"a socket in place of the reply pipe":   {[]*os.File{socket, socket, requestRead, other}, "invalid gate pairing descriptors"},
		"the pipes the wrong way round":         {[]*os.File{socket, socket, requestWrite, replyRead}, "invalid gate pairing descriptors"},
		"a missing reply pipe":                  {[]*os.File{socket, socket, requestRead}, "invalid gate pairing descriptors"},
		"a regular file in place of a pipe":     {[]*os.File{socket, socket, nullFile(t), replyWrite}, "invalid gate pairing descriptors"},
	} {
		t.Run(name, func(t *testing.T) {
			out := runGateChild(t, "pair-pipes", tc.files)
			if !strings.Contains(out, tc.want) {
				t.Fatalf("got %s, want %s", out, tc.want)
			}
		})
	}
}

func nullFile(t *testing.T) *os.File {
	t.Helper()
	f, err := os.Open("/dev/null")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

func TestGateBootstrapRefusesInvalidIdentitiesAndHomes(t *testing.T) {
	for _, tc := range []struct {
		ids  [4]uint32
		home string
	}{
		{[4]uint32{0, 2, 3, 4}, "/tmp"}, {[4]uint32{1, 0, 3, 4}, "/tmp"},
		{[4]uint32{1, 2, 0, 4}, "/tmp"}, {[4]uint32{1, 2, 3, 0}, "/tmp"},
		{[4]uint32{^uint32(0), 2, 3, 4}, "/tmp"}, {[4]uint32{1, ^uint32(0), 3, 4}, "/tmp"},
		{[4]uint32{1, 2, ^uint32(0), 4}, "/tmp"}, {[4]uint32{1, 2, 3, ^uint32(0)}, "/tmp"},
		{[4]uint32{1, 2, 1, 4}, "/tmp"}, {[4]uint32{1, 2, 3, 2}, "/tmp"},
		{[4]uint32{1, 2, 3, 4}, "/"}, {[4]uint32{1, 2, 3, 4}, "relative"}, {[4]uint32{1, 2, 3, 4}, "/tmp/../tmp"},
		{[4]uint32{1, 2, 3, 4}, "/Users/a\"b"}, {[4]uint32{1, 2, 3, 4}, "/Users/a\\b"}, {[4]uint32{1, 2, 3, 4}, "/Users/a\nb"},
	} {
		reached := false
		err := bootstrapGateWith(supervisorMetadata{tc.ids[0], tc.ids[1], tc.ids[2], tc.ids[3], tc.home}, 1234, "/bin/true", nil, func(string, []string, []string) error {
			reached = true
			return nil
		})
		if err == nil || reached {
			t.Fatalf("accepted %+v", tc)
		}
	}
}

func resolvedTempHome(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(dir, "home")
	if err := os.Mkdir(home, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "marker"), []byte("private"), 0644); err != nil {
		t.Fatal(err)
	}
	return home
}

func catUnderProfile(t *testing.T, profile, path string) (string, error) {
	t.Helper()
	out, err := exec.Command(sandboxExecPath, "-p", profile, "/bin/cat", path).CombinedOutput()
	return string(out), err
}

func TestGateSandboxProfileDeniesTheHomeByItsResolvedPath(t *testing.T) {
	home := resolvedTempHome(t)
	marker := filepath.Join(home, "marker")
	profile, err := gateSandboxProfile(home)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := catUnderProfile(t, profile, marker); err == nil || !strings.Contains(out, "Operation not permitted") {
		t.Fatalf("the profile left the home readable: %q %v", out, err)
	}
	other := resolvedTempHome(t)
	otherProfile, err := gateSandboxProfile(other)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := catUnderProfile(t, otherProfile, marker); err != nil || out != "private" {
		t.Fatalf("a profile for another home denied this one: %q %v", out, err)
	}
}

func TestGateSandboxProfileNamingALinkDeniesNothing(t *testing.T) {
	home := resolvedTempHome(t)
	link := filepath.Join(filepath.Dir(home), "link")
	if err := os.Symlink(home, link); err != nil {
		t.Fatal(err)
	}
	profile, err := gateSandboxProfile(link)
	if err != nil {
		t.Fatal(err)
	}
	if out, err := catUnderProfile(t, profile, filepath.Join(home, "marker")); err != nil || out != "private" {
		t.Fatalf("a profile that names a link denied the target: %q %v", out, err)
	}
}

func TestGateSandboxProfileDeniesUsersAndVolumes(t *testing.T) {
	profile, err := gateSandboxProfile("/Library/Application Support/taskto-person")
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/Users", "/Volumes"} {
		if out, err := exec.Command(sandboxExecPath, "-p", profile, "/bin/ls", path).CombinedOutput(); err == nil {
			t.Fatalf("listed %s: %s", path, out)
		}
	}
	if out, err := exec.Command(sandboxExecPath, "-p", profile, "/bin/ls", "/Library").CombinedOutput(); err != nil {
		t.Fatalf("the profile denied /Library: %s %v", out, err)
	}
}

func TestGateSandboxProfileRefusesAHomeThatEscapesTheString(t *testing.T) {
	for _, home := range []string{"/Users/a\"))(allow default)(\"", "/Users/a\\", "/Users/a\nb", "/Users/a\x7fb"} {
		if _, err := gateSandboxProfile(home); err == nil {
			t.Fatalf("accepted %q", home)
		}
	}
}

func TestGateIDsAreReadFromTheKernelProcessTable(t *testing.T) {
	ids, err := readProcessIDs(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	if int(ids.ruid) != os.Getuid() || int(ids.euid) != os.Geteuid() || int(ids.suid) != os.Getuid() || int(ids.rgid) != os.Getgid() || int(ids.svgid) != os.Getgid() {
		t.Fatalf("kern.proc says %+v, the process says %d/%d/%d/%d", ids, os.Getuid(), os.Geteuid(), os.Getgid(), os.Getegid())
	}
	if _, err := readProcessIDs(syscall.Getpid() + 1<<22); err == nil {
		t.Fatal("read a process that does not exist")
	}
}

func TestGateIdentityIsOnlyTheGateAccountWithNoGroupsLeft(t *testing.T) {
	good := processIDs{ruid: 395, euid: 395, suid: 395, rgid: 396, svgid: 396}
	for name, tc := range map[string]struct {
		ids    processIDs
		egid   int
		groups []int
		want   bool
	}{
		"no groups":                                {good, 396, nil, true},
		"the effective group only":                 {processIDs{395, 395, 395, 396, 396, []uint32{396}}, 396, []int{396}, true},
		"a supplementary group":                    {processIDs{395, 395, 395, 396, 396, []uint32{396, 20}}, 396, []int{396, 20}, false},
		"a group only getgroups sees":              {good, 396, []int{20}, false},
		"a group only kern.proc sees":              {processIDs{395, 395, 395, 396, 396, []uint32{20}}, 396, nil, false},
		"a different real user":                    {processIDs{0, 395, 395, 396, 396, nil}, 396, nil, false},
		"a different effective user":               {processIDs{395, 0, 395, 396, 396, nil}, 396, nil, false},
		"root as the saved user":                   {processIDs{395, 395, 0, 396, 396, nil}, 396, nil, false},
		"a different real group":                   {processIDs{395, 395, 395, 0, 396, nil}, 396, nil, false},
		"root as the saved group":                  {processIDs{395, 395, 395, 396, 0, nil}, 396, nil, false},
		"a different effective group":              {good, 0, nil, false},
		"a user above 2^31 that is not the gate's": {processIDs{3000000000, 3000000000, 3000000000, 396, 396, nil}, 396, nil, false},
	} {
		uid := uint32(395)
		if got := gateProcessIDsMatch(tc.ids, tc.egid, tc.groups, uid, 396); got != tc.want {
			t.Errorf("%s: got %t, want %t", name, got, tc.want)
		}
	}
	high := processIDs{ruid: 3000000000, euid: 3000000000, suid: 3000000000, rgid: 3000000001, svgid: 3000000001}
	if !gateProcessIDsMatch(high, 3000000001, nil, 3000000000, 3000000001) {
		t.Error("ids above 2^31 refused")
	}
}
