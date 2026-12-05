package nodes

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/unix"
)

func TestGateBootstrapInvalidInputs(t *testing.T) {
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
	} {
		if err := bootstrapGate(supervisorMetadata{tc.ids[0], tc.ids[1], tc.ids[2], tc.ids[3], tc.home}, 1234); err == nil {
			t.Fatalf("accepted %+v", tc)
		}
	}
}

func bootstrapFixtureIDs() (uint32, uint32, uint32, uint32) {
	if os.Getenv("TASKTO_BOOTSTRAP_HIGH") == "1" {
		return 3000000000, 3000000001, 3000000002, 3000000003
	}
	return 12345, 12346, 12347, 12348
}

func TestGateBootstrapKeepsIDsAbove2To31(t *testing.T) {
	if os.Getenv("TASKTO_BOOTSTRAP_TEST") != "1" || os.Getenv("TASKTO_GATE_ACTUAL_BINARY") != "" {
		t.Skip("requires a disposable privileged Linux container")
	}
	dir, err := os.MkdirTemp("/", "taskto-gate-high-")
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
	if err := os.Chown(home, 3000000002, 3000000003); err != nil {
		t.Fatal(err)
	}
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	socket := os.NewFile(uintptr(pair[0]), "gate")
	peer := os.NewFile(uintptr(pair[1]), "peer")
	extra, err := os.Open("/dev/null")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = socket.Close(); _ = peer.Close(); _ = extra.Close() }()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(binary, "-test.run=^TestGateBootstrapChild$")
	cmd.Env = append(os.Environ(), "TASKTO_BOOTSTRAP_CHILD=1", "TASKTO_BOOTSTRAP_HIGH=1", "TASKTO_BOOTSTRAP_HOME="+home, "TASKTO_BOOTSTRAP_FIXTURE="+binary)
	pipes := testPairPipes(t)
	cmd.ExtraFiles = []*os.File{socket, socket, pipes.gateRequest, pipes.gateReply, extra}
	output, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(output), "gate-ran") {
		t.Fatalf("bootstrap with IDs above 2^31: %s %v", output, err)
	}
}

func TestGateBootstrapRefusesASkewedSavedGroupBeforeExec(t *testing.T) {
	if os.Getenv("TASKTO_BOOTSTRAP_TEST") != "1" {
		t.Skip("requires a disposable privileged Linux container")
	}
	dir, err := os.MkdirTemp("/", "taskto-gate-skew-")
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
	if err := os.Chown(home, 12347, 12348); err != nil {
		t.Fatal(err)
	}
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	socket := os.NewFile(uintptr(pair[0]), "gate")
	peer := os.NewFile(uintptr(pair[1]), "peer")
	extra, err := os.Open("/dev/null")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = socket.Close(); _ = peer.Close(); _ = extra.Close() }()
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(binary, "-test.run=^TestGateBootstrapChild$")
	cmd.Env = append(os.Environ(), "TASKTO_BOOTSTRAP_CHILD=1", "TASKTO_BOOTSTRAP_SKEW=1", "TASKTO_BOOTSTRAP_HOME="+home)
	pipes := testPairPipes(t)
	cmd.ExtraFiles = []*os.File{socket, socket, pipes.gateRequest, pipes.gateReply, extra}
	output, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(output), "bootstrap-refused") || strings.Contains(string(output), "exec-reached") {
		t.Fatalf("bootstrap with a skewed saved group: %s %v", output, err)
	}
}

func useBootstrapAccounts(t *testing.T, change string, gateUID, gateGID, nodeUID, nodeGID uint32, home string) {
	t.Helper()
	if home == "" {
		return
	}
	if _, err := os.Lstat(home); err != nil {
		return
	}
	dir, err := os.MkdirTemp("/", "taskto-gate-accounts-")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	witness, err := captureAccountWitness("person", home, nodeUID)
	if err != nil {
		t.Fatal(err)
	}
	witnessPath := filepath.Join(dir, "accounts.json")
	if err := provisionAccountWitnessAt(witnessPath, witness); err != nil {
		t.Fatal(err)
	}
	loginUID := nodeUID
	switch change {
	case "login":
		loginUID++
	case "home":
		if err := os.Remove(home); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(home, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chown(home, int(nodeUID), int(nodeGID)); err != nil {
			t.Fatal(err)
		}
	}
	passwd := filepath.Join(dir, "passwd")
	records := fmt.Sprintf("person:x:%d:%d::%s:/bin/sh\n%s:x:%d:%d::/nonexistent:/bin/false\n", loginUID, nodeGID, home, installerGateAccount, gateUID, gateGID)
	if err := os.WriteFile(passwd, []byte(records), 0600); err != nil {
		t.Fatal(err)
	}
	accountWitnessPath, gatePasswdPath = witnessPath, passwd
}

func TestGateBootstrapRefusesAccountsThatAreNotTheInstalledOnesBeforeAnythingIsMounted(t *testing.T) {
	if os.Getenv("TASKTO_BOOTSTRAP_TEST") != "1" {
		t.Skip("requires a disposable privileged Linux container")
	}
	for _, change := range []string{"login", "home"} {
		t.Run(change, func(t *testing.T) {
			dir, err := os.MkdirTemp("/", "taskto-gate-replaced-")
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
			_, _, nodeUID, nodeGID := bootstrapFixtureIDs()
			if err := os.Chown(home, int(nodeUID), int(nodeGID)); err != nil {
				t.Fatal(err)
			}
			pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
			if err != nil {
				t.Fatal(err)
			}
			socket := os.NewFile(uintptr(pair[0]), "gate")
			peer := os.NewFile(uintptr(pair[1]), "peer")
			extra, err := os.Open("/dev/null")
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = socket.Close(); _ = peer.Close(); _ = extra.Close() }()
			binary, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command(binary, "-test.run=^TestGateBootstrapChild$")
			cmd.Env = append(os.Environ(), "TASKTO_BOOTSTRAP_CHILD=1", "TASKTO_BOOTSTRAP_ACCOUNTS="+change, "TASKTO_BOOTSTRAP_HOME="+home)
			pipes := testPairPipes(t)
			cmd.ExtraFiles = []*os.File{socket, socket, pipes.gateRequest, pipes.gateReply, extra}
			output, err := cmd.CombinedOutput()
			if err != nil || !strings.Contains(string(output), "bootstrap-refused") || strings.Contains(string(output), "exec-reached") {
				t.Fatalf("bootstrap with %s changed: %s %v", change, output, err)
			}
		})
	}
}

func TestGateBootstrapChild(t *testing.T) {
	if os.Getenv("TASKTO_BOOTSTRAP_CHILD") != "1" {
		return
	}
	gateUID, gateGID, nodeUID, nodeGID := bootstrapFixtureIDs()
	useBootstrapAccounts(t, os.Getenv("TASKTO_BOOTSTRAP_ACCOUNTS"), gateUID, gateGID, nodeUID, nodeGID, os.Getenv("TASKTO_BOOTSTRAP_HOME"))
	if os.Getenv("TASKTO_BOOTSTRAP_ACCOUNTS") != "" {
		err := bootstrapGateWith(supervisorMetadata{gateUID, gateGID, nodeUID, nodeGID, os.Getenv("TASKTO_BOOTSTRAP_HOME")}, testPID(os.Getppid()), func() error {
			fmt.Println("exec-reached")
			return errors.New("exec reached")
		})
		if !errors.Is(err, errAccountReplaced) {
			t.Fatalf("got %v", err)
		}
		fmt.Println("bootstrap-refused")
		return
	}
	if os.Getenv("TASKTO_BOOTSTRAP_SKEW") == "1" {
		setGateResgid = func(rgid, egid, sgid int) error { return syscall.Setresgid(rgid, egid, sgid+1) }
		err := bootstrapGateWith(supervisorMetadata{gateUID, gateGID, nodeUID, nodeGID, os.Getenv("TASKTO_BOOTSTRAP_HOME")}, testPID(os.Getppid()), func() error {
			fmt.Println("exec-reached")
			return errors.New("exec reached")
		})
		if err == nil || err.Error() != "gate identity verification failed" {
			t.Fatalf("got %v", err)
		}
		fmt.Println("bootstrap-refused")
		return
	}
	err := bootstrapGateWith(supervisorMetadata{gateUID, gateGID, nodeUID, nodeGID, os.Getenv("TASKTO_BOOTSTRAP_HOME")}, testPID(os.Getppid()), func() error {
		fd := uintptr(gateSocketFD + 4)
		flags, err := unix.FcntlInt(fd, unix.F_GETFD, 0)
		if err != nil {
			return fmt.Errorf("fixture descriptor was not kept open until exec: %w", err)
		}
		if flags&unix.FD_CLOEXEC == 0 {
			return fmt.Errorf("fixture descriptor not marked close-on-exec: flags %d", flags)
		}
		for _, fd := range []uintptr{gatePairRequestFD, gatePairReplyFD} {
			flags, err := unix.FcntlInt(fd, unix.F_GETFD, 0)
			if err != nil || flags&unix.FD_CLOEXEC != 0 {
				return fmt.Errorf("pairing descriptor %d is not kept for the gate (flags %d): %w", fd, flags, err)
			}
		}
		fixture := os.Getenv("TASKTO_BOOTSTRAP_FIXTURE")
		if actual := os.Getenv("TASKTO_GATE_ACTUAL_BINARY"); actual != "" {
			return unix.Exec(actual, []string{actual, "node", "gate"}, []string{"PATH=/usr/bin:/bin", "LANG=C"})
		}
		return unix.Exec(fixture, []string{fixture, "-test.run=^TestGateMetadataExecChild$"}, []string{"TASKTO_METADATA_EXEC_CHILD=1", "TASKTO_BOOTSTRAP_HIGH=" + os.Getenv("TASKTO_BOOTSTRAP_HIGH"), "TASKTO_BOOTSTRAP_HOME=" + os.Getenv("TASKTO_BOOTSTRAP_HOME")})
	})
	t.Fatalf("bootstrap failed: %v", err)
}

func TestGateBootstrapFixture(t *testing.T) {
	if os.Getenv("TASKTO_BOOTSTRAP_TEST") != "1" {
		t.Skip("requires a disposable privileged Linux container")
	}
	dir, err := os.MkdirTemp("/", "taskto-gate-bootstrap-")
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
	if err := os.Chown(home, 12347, 12348); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "marker"), []byte("private"), 0644); err != nil {
		t.Fatal(err)
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		home       string
		badReserve bool
		wantError  string
	}{
		{home, false, ""},
		{home + "/missing", false, "invalid gate bootstrap home"},
		{home, true, "invalid gate metadata reservation"},
	} {
		pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
		if err != nil {
			t.Fatal(err)
		}
		socket := os.NewFile(uintptr(pair[0]), "gate")
		peer := os.NewFile(uintptr(pair[1]), "peer")
		extra, err := os.Open("/dev/null")
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command(binary, "-test.run=^TestGateBootstrapChild$")
		cmd.Env = append(os.Environ(), "TASKTO_BOOTSTRAP_CHILD=1", "TASKTO_BOOTSTRAP_HOME="+test.home, "TASKTO_BOOTSTRAP_FIXTURE="+binary)
		reserved := socket
		if test.badReserve {
			reserved = peer
		}
		pipes := testPairPipes(t)
		cmd.ExtraFiles = []*os.File{socket, reserved, pipes.gateRequest, pipes.gateReply, extra}
		output, err := cmd.CombinedOutput()
		_ = socket.Close()
		_ = peer.Close()
		_ = extra.Close()
		if test.wantError == "" {
			if actual := os.Getenv("TASKTO_GATE_ACTUAL_BINARY"); actual != "" {
				if err == nil || !strings.Contains(string(output), "node credentials not enabled") {
					t.Fatalf("actual gate entry: %s %v", output, err)
				}
			} else if err != nil || !strings.Contains(string(output), "gate-ran") {
				t.Fatalf("successful bootstrap: %s %v", output, err)
			}
		} else if err == nil || strings.Contains(string(output), "gate-ran") || !strings.Contains(string(output), test.wantError) {
			t.Fatalf("failed bootstrap: %s %v", output, err)
		}
	}
}

func TestGateHomeSelection(t *testing.T) {
	if os.Getenv("TASKTO_BOOTSTRAP_TEST") != "1" {
		t.Skip("requires a disposable privileged Linux container")
	}
	dir, err := os.MkdirTemp("/", "taskto-gate-home-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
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

func TestGateMetadataExecChild(t *testing.T) {
	if os.Getenv("TASKTO_METADATA_EXEC_CHILD") != "1" {
		return
	}
	if gateUID, gateGID, _, _ := bootstrapFixtureIDs(); uint32(os.Getuid()&math.MaxUint32) != gateUID || uint32(os.Getgid()&math.MaxUint32) != gateGID {
		t.Fatal("identity not dropped")
	}
	if target, _ := os.Readlink("/proc/self/fd/5"); target == "/dev/null" {
		t.Fatal("unrelated descriptor survived exec")
	}
	socket, _, err := verifiedGateSocket()
	if err != nil {
		t.Fatalf("verified entry: %v", err)
	}
	_ = socket.Close()
	if _, err := unix.FcntlInt(gateMetadataFD, unix.F_GETFD, 0); err == nil {
		t.Fatal("metadata descriptor not consumed")
	}
	if _, err := os.Stat(filepath.Join(os.Getenv("TASKTO_BOOTSTRAP_HOME"), "marker")); err == nil {
		t.Fatal("home remains visible")
	}
	fmt.Println("gate-ran")
}

func TestGateMetadataDescriptorGuards(t *testing.T) {
	if os.Getuid() != 0 {
		t.Skip("requires root-owned metadata")
	}
	if os.Getenv("TASKTO_METADATA_GUARD_CHILD") != "1" {
		binary, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		reserved, err := os.Open("/dev/null")
		if err != nil {
			t.Fatal(err)
		}
		defer reserved.Close()
		cmd := exec.CommandContext(t.Context(), binary, "-test.run=^TestGateMetadataDescriptorGuards$")
		cmd.Env = append(os.Environ(), "TASKTO_METADATA_GUARD_CHILD=1")
		cmd.ExtraFiles = []*os.File{reserved, reserved}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("metadata guard subprocess: %s %v", out, err)
		}
		return
	}
	const nodePID = 1234
	m := gateMetadata{supervisorMetadata{12345, 12346, 12347, 12348, "/home/person"}, nodePID}
	invalid := m
	invalid.NodePID = 0
	if err := installGateMetadata(invalid); err == nil {
		t.Fatal("accepted a missing node PID")
	}
	if err := installGateMetadata(m); err != nil {
		t.Fatal(err)
	}
	got, err := readGateMetadata()
	if err != nil || got != m {
		t.Fatalf("metadata: %+v %v", got, err)
	}
	if _, err := readGateMetadata(); err == nil {
		t.Fatal("reused consumed descriptor")
	}
	fd, err := unix.MemfdCreate("unsealed", unix.MFD_ALLOW_SEALING)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(m.supervisorMetadata)
	if err != nil {
		t.Fatal(err)
	}
	data = append(binary.BigEndian.AppendUint32(nil, nodePID), data...)
	if n, err := unix.Write(fd, data); err != nil || n != len(data) {
		t.Fatalf("write unsealed fixture: %d %v", n, err)
	}
	if fd != gateMetadataFD {
		if err := unix.Dup3(fd, gateMetadataFD, 0); err != nil {
			t.Fatal(err)
		}
		_ = unix.Close(fd)
	}
	if _, err := readGateMetadata(); err == nil {
		t.Fatal("accepted unsealed metadata")
	}
}

func testPairPipes(t *testing.T) *pairPipes {
	t.Helper()
	pipes, err := newPairPipes()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pipes.closeAll)
	return pipes
}

func TestGateBootstrapRefusesWrongPairingDescriptorsBeforeExec(t *testing.T) {
	if os.Getenv("TASKTO_BOOTSTRAP_TEST") != "1" || os.Getenv("TASKTO_GATE_ACTUAL_BINARY") != "" {
		t.Skip("requires a disposable privileged Linux container")
	}
	dir, err := os.MkdirTemp("/", "taskto-gate-pairing-")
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
	if err := os.Chown(home, 12347, 12348); err != nil {
		t.Fatal(err)
	}
	pair, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Fatal(err)
	}
	socket := os.NewFile(uintptr(pair[0]), "gate")
	peer := os.NewFile(uintptr(pair[1]), "peer")
	null, err := os.Open("/dev/null")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = socket.Close(); _ = peer.Close(); _ = null.Close() }()
	pipes := testPairPipes(t)
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name           string
		request, reply *os.File
	}{
		{"missing", nil, nil},
		{"only the request", pipes.gateRequest, nil},
		{"only the reply", nil, pipes.gateReply},
		{"swapped", pipes.gateReply, pipes.gateRequest},
		{"the supervisor's write end", pipes.supervisorRequest, pipes.gateReply},
		{"a socket", socket, socket},
		{"a device", null, null},
	} {
		cmd := exec.Command(binary, "-test.run=^TestGateBootstrapChild$")
		cmd.Env = append(os.Environ(), "TASKTO_BOOTSTRAP_CHILD=1", "TASKTO_BOOTSTRAP_HOME="+home, "TASKTO_BOOTSTRAP_FIXTURE="+binary)
		cmd.ExtraFiles = []*os.File{socket, socket, tc.request, tc.reply}
		output, err := cmd.CombinedOutput()
		if err == nil || strings.Contains(string(output), "gate-ran") || !strings.Contains(string(output), "invalid gate pairing descriptors") {
			t.Errorf("%s: %s %v", tc.name, output, err)
		}
	}
}
