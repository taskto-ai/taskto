package shellterm

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/ptyio"
)

type probeReport struct {
	Env        []string
	Dir        string
	Privileges []string
	Admin      bool
}

func TestMain(m *testing.M) {
	if len(os.Args) == 3 {
		switch os.Args[1] {
		case "sleeper":
			writePID(os.Args[2])
			time.Sleep(5 * time.Minute)
			os.Exit(0)
		case "detach":
			os.Exit(startAway("sleeper", os.Args[2], windows.DETACHED_PROCESS|windows.CREATE_NEW_PROCESS_GROUP))
		case "detach-holder":
			os.Exit(startAway("holder", os.Args[2], windows.DETACHED_PROCESS|windows.CREATE_NEW_PROCESS_GROUP))
		case "breakaway":
			os.Exit(startAway("sleeper", os.Args[2], windows.CREATE_BREAKAWAY_FROM_JOB))
		case "holder":
			os.Exit(holdOwnJob(os.Args[2]))
		case "probe":
			os.Exit(probe(os.Args[2]))
		case "node":
			os.Exit(actAsNode(os.Args[2]))
		}
	}
	flag.Parse()
	if errors.Is(ordinaryUser(), ErrRoot) && os.Getenv(againEnv) == "" {
		if err := flag.Set("test.run", "^TestWindowsTheTestsRunAgainWithoutTheAdministratorsRights$"); err != nil {
			panic(err)
		}
	}
	os.Exit(m.Run())
}

const againEnv = "TASKTO_TEST_AGAIN"

func writeWhole(path string, data []byte) {
	_ = os.WriteFile(path+".tmp", data, 0o600)
	_ = os.Rename(path+".tmp", path)
}

func writePID(path string) { writeWhole(path, []byte(strconv.Itoa(os.Getpid()))) }

func startAway(mode, path string, flags uint32) int {
	cmd := exec.Command(testProgram(), mode, path)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: flags}
	if err := cmd.Start(); err != nil {
		writeWhole(path, []byte("refused: "+err.Error()))
		return 1
	}
	return 0
}

func holdOwnJob(path string) int {
	id, err := os.ReadFile(path + ".id")
	if err != nil {
		return 1
	}
	if _, err := openJob(string(id)); err != nil {
		writeWhole(path, []byte("refused: "+err.Error()))
		return 1
	}
	writePID(path)
	time.Sleep(5 * time.Minute)
	return 0
}

func probe(path string) int {
	report := probeReport{Env: os.Environ()}
	report.Dir, _ = os.Getwd()
	token := windows.GetCurrentProcessToken()
	var n uint32
	_ = windows.GetTokenInformation(token, windows.TokenPrivileges, nil, 0, &n)
	buf := make([]byte, n)
	if windows.GetTokenInformation(token, windows.TokenPrivileges, &buf[0], n, &n) != nil {
		return 1
	}
	privileges := make([]windows.LUIDAndAttributes, binary.LittleEndian.Uint32(buf))
	if _, err := binary.Decode(buf[4:], binary.LittleEndian, privileges); err != nil {
		return 1
	}
	for _, p := range privileges {
		report.Privileges = append(report.Privileges, strconv.Itoa(int(p.Luid.LowPart)))
	}
	groups, err := token.GetTokenGroups()
	if err != nil {
		return 1
	}
	for _, g := range groups.AllGroups() {
		if g.Sid.IsWellKnown(windows.WinBuiltinAdministratorsSid) && g.Attributes&windows.SE_GROUP_ENABLED != 0 {
			report.Admin = true
		}
	}
	data, _ := json.Marshal(report)
	writeWhole(path, data)
	return 0
}

func actAsNode(dir string) int {
	e, err := New(testConfig(dir))
	if err != nil {
		return 1
	}
	e.cfg.Records = filepath.Join(dir, "records")
	folder, err := OpenHome(e.cfg.Account)
	if err != nil {
		return 1
	}
	t, err := e.Open(context.Background(), folder, Command{}, testSize)
	if err != nil {
		return 1
	}
	writeWhole(filepath.Join(dir, "held.id"), []byte(t.ID()))
	lines := run("detach", filepath.Join(dir, "child")) + "\r"
	if os.Getenv("TASKTO_TEST_HOLD") != "" {
		lines += run("detach-holder", filepath.Join(dir, "held")) + "\r"
	}
	_, _ = t.Input([]byte(lines))
	time.Sleep(5 * time.Minute)
	return 0
}

var testSize = ptyio.Size{Cols: 90, Rows: 30}

func testProgram() string {
	exe, err := os.Executable()
	if err != nil {
		panic(err)
	}
	return exe
}

func run(mode, path string) string {
	return `"` + testProgram() + `" ` + mode + ` "` + path + `"`
}

func testConfig(home string) Config {
	shell, err := ShellProgram("cmd")
	if err != nil {
		panic(err)
	}
	return Config{Exe: testProgram(), Account: Account{Name: "person", Home: home, Shell: shell}}
}

func realDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func newEngine(t *testing.T, change func(*Config)) *Engine {
	t.Helper()
	cfg := testConfig(realDir(t))
	if change != nil {
		change(&cfg)
	}
	e, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(e.Close)
	return e
}

func openHome(t *testing.T, e *Engine) *Terminal {
	t.Helper()
	folder, err := OpenHome(e.cfg.Account)
	if err != nil {
		t.Fatal(err)
	}
	defer folder.Close()
	term, err := e.Open(t.Context(), folder, Command{}, testSize)
	if err != nil {
		t.Fatal(err)
	}
	return term
}

func typeIn(t *testing.T, term *Terminal, line string) {
	t.Helper()
	if n, err := term.Input([]byte(line + "\r")); err != nil || n != len(line)+1 {
		t.Fatalf("%d bytes taken: %v", n, err)
	}
}

func readUntil(t *testing.T, term *Terminal, want string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	var out strings.Builder
	var pos int64
	for !strings.Contains(out.String(), want) {
		start, data, err := term.Read(ctx, pos)
		if errors.Is(err, io.EOF) || err != nil {
			t.Fatalf("waiting for %q after %q: %v", want, out.String(), err)
		}
		out.Write(data)
		pos = start + int64(len(data))
	}
	return out.String()
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func written(t *testing.T, path string) string {
	t.Helper()
	var data []byte
	eventually(t, filepath.Base(path), func() bool {
		var err error
		data, err = os.ReadFile(path)
		return err == nil
	})
	return string(data)
}

type watched struct{ handle windows.Handle }

func watch(t *testing.T, path string) watched {
	t.Helper()
	said := written(t, path)
	pid, err := strconv.ParseUint(said, 10, 32)
	if err != nil {
		t.Fatalf("the program said %q", said)
	}
	h, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = windows.TerminateProcess(h, 1)
		_ = windows.CloseHandle(h)
	})
	return watched{h}
}

func (w watched) alive() bool {
	state, _ := windows.WaitForSingleObject(w.handle, 0)
	return state == uint32(windows.WAIT_TIMEOUT)
}

func (w watched) ends(t *testing.T, what string) {
	t.Helper()
	const signalled = 2000
	if state, err := windows.WaitForSingleObject(w.handle, signalled); err != nil || state != windows.WAIT_OBJECT_0 {
		t.Errorf("%s is still running: %d %v", what, state, err)
	}
}

func consoleHosts(t *testing.T) []uint32 {
	t.Helper()
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = windows.CloseHandle(snapshot) }()
	var hosts []uint32
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		if entry.ParentProcessID == windows.GetCurrentProcessId() && strings.EqualFold(windows.UTF16ToString(entry.ExeFile[:]), "conhost.exe") {
			hosts = append(hosts, entry.ProcessID)
		}
	}
	slices.Sort(hosts)
	return hosts
}
