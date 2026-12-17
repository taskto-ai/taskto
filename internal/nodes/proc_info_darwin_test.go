package nodes

import (
	"encoding/binary"
	"net"
	"os"
	"slices"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

func procArgs(count uint32, path string, padding int, argv ...string) []byte {
	raw := binary.NativeEndian.AppendUint32(nil, count)
	raw = append(raw, path...)
	raw = append(raw, make([]byte, padding)...)
	for _, arg := range argv {
		raw = append(raw, arg...)
		raw = append(raw, 0)
	}
	return append(raw, "HOME=/x\x00"...)
}

func TestTheProcessArgumentsAreReadInTheirOneForm(t *testing.T) {
	path, argv, err := parseProcessArguments(procArgs(3, "/p/taskto", 4, "/p/taskto", "node", "run"))
	if err != nil || path != "/p/taskto" || !slices.Equal(argv, []string{"/p/taskto", "node", "run"}) {
		t.Fatalf("%q %q %v", path, argv, err)
	}
}

func TestTheProcessArgumentsRefuseWhatIsNotInTheirForm(t *testing.T) {
	for name, raw := range map[string][]byte{
		"short":         {1, 0},
		"no count":      procArgs(0, "/p", 1),
		"too many":      procArgs(procArgumentsMax+1, "/p", 1, strings.Split(strings.Repeat("a,", procArgumentsMax+1), ",")[:procArgumentsMax+1]...),
		"empty path":    append(append(binary.NativeEndian.AppendUint32(nil, 1), 0), "arg\x00"...),
		"negative":      procArgs(1<<31, "/p", 1, "a"),
		"no path":       append(binary.NativeEndian.AppendUint32(nil, 1), 0, 0),
		"unterminated":  append(binary.NativeEndian.AppendUint32(nil, 1), []byte("/p\x00\x00arg")...),
		"fewer than it": procArgs(3, "/p", 1, "a"),
	} {
		if _, _, err := parseProcessArguments(raw); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestTheKernelAnswersForThisProcess(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.Open(self)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = want.Close() }()
	wantInfo, err := want.Stat()
	if err != nil {
		t.Fatal(err)
	}
	path, err := processPath(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	gotInfo, err := os.Stat(path)
	if err != nil || !os.SameFile(wantInfo, gotInfo) {
		t.Fatalf("path %q: %v", path, err)
	}
	_, argv, err := processArguments(os.Getpid())
	if err != nil || !slices.Equal(argv, os.Args) {
		t.Fatalf("%q %q %v", argv, os.Args, err)
	}
}

func TestThePidVersionIsTheOneTheSocketsAuditTokenNames(t *testing.T) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	file := os.NewFile(uintptr(fds[0]), "pair")
	other := os.NewFile(uintptr(fds[1]), "pair peer")
	defer func() { _ = file.Close(); _ = other.Close() }()
	conn, err := net.FileConn(file)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	token, err := socketPeerToken(fds[0])
	if err != nil {
		t.Fatal(err)
	}
	version, err := processPIDVersion(os.Getpid())
	if err != nil || version != token.Version {
		t.Fatalf("version %d, token %d: %v", version, token.Version, err)
	}
}
