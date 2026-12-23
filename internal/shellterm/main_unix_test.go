//go:build linux || darwin

package shellterm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"

	"taskto.ai/taskto/internal/ptyio"
)

const plantedFD = 200

type probeReport struct {
	Argv        []string
	Env         []string
	Dir         string
	Descriptors []int
	NoNewPrivs  string
	Umask       int
	DeathSignal int
}

var deathSignal = parentDeathSignal()

func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == "-probe" {
		probe()
	}
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case HelperArg:
			os.Exit(RunHelper())
		case "node":
			if len(os.Args) == 3 {
				os.Exit(actAsNode(os.Args[2]))
			}
			probe()
		case "sleeper":
			writePID(os.Args[2])
			time.Sleep(5 * time.Minute)
			os.Exit(0)
		case "session", "detach":
			os.Exit(leaveSession(os.Args[1] == "session", os.Args[2]))
		}
	}
	os.Exit(m.Run())
}

func probe() {
	report := probeReport{Argv: os.Args, Env: os.Environ(), Descriptors: []int{}}
	for fd := 3; fd < 256; fd++ {
		var st unix.Stat_t
		if unix.Fstat(fd, &st) != nil {
			continue
		}
		switch st.Mode & unix.S_IFMT {
		case unix.S_IFSOCK, unix.S_IFDIR, unix.S_IFCHR:
			report.Descriptors = append(report.Descriptors, fd)
		default:
			if fd >= plantedFD {
				report.Descriptors = append(report.Descriptors, fd)
			}
		}
	}
	report.Umask, report.DeathSignal = unix.Umask(0), deathSignal
	report.Dir, _ = os.Getwd()
	status, _ := os.ReadFile("/proc/self/status")
	for line := range strings.Lines(string(status)) {
		if v, ok := strings.CutPrefix(line, "NoNewPrivs:"); ok {
			report.NoNewPrivs = strings.TrimSpace(v)
		}
	}
	raw, _ := json.Marshal(report)
	fmt.Printf("%s\n", raw)
	os.Exit(0)
}

func writePID(path string) {
	_ = os.WriteFile(path+".tmp", []byte(strconv.Itoa(os.Getpid())), 0o600)
	_ = os.Rename(path+".tmp", path)
}

func leaveSession(stay bool, path string) int {
	cmd := exec.Command(testProgram(), "sleeper", path)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if cmd.Start() != nil {
		return 1
	}
	if stay {
		_ = cmd.Wait()
	}
	return 0
}

func actAsNode(dir string) int {
	cfg := testConfig(dir)
	cfg.Records = filepath.Join(dir, "records")
	cfg.Scope = os.Getenv("TASKTO_TEST_SCOPE")
	e, err := New(cfg)
	if err != nil {
		return 1
	}
	folder, err := OpenHome(e.cfg.Account)
	if err != nil {
		return 1
	}
	t, err := e.Open(context.Background(), folder, Command{}, testSize)
	if err != nil {
		return 1
	}
	_, _ = t.Input([]byte("trap '' HUP\n" + run("sleeper", filepath.Join(dir, "child")) + " &\n" + run("detach", filepath.Join(dir, "detached")) + "\n"))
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
	return "'" + testProgram() + "' " + mode + " '" + path + "'"
}

func testConfig(home string) Config {
	return Config{
		Exe:     testProgram(),
		Account: Account{Name: "person", Home: home, Shell: "/bin/sh"},
		Path:    "/usr/bin:/bin", Lang: "C.UTF-8", TempDir: "/tmp",
	}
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

func probeShell(t *testing.T) string {
	t.Helper()
	path := filepath.Join(realDir(t), "probe")
	if err := os.Symlink(testProgram(), path); err != nil {
		t.Fatal(err)
	}
	return path
}

func openHome(t *testing.T, e *Engine) *Terminal {
	t.Helper()
	folder, err := OpenHome(e.cfg.Account)
	if err != nil {
		t.Fatal(err)
	}
	defer folder.Close()
	return openIn(t, e, folder)
}

func openIn(t *testing.T, e *Engine, folder *Folder) *Terminal {
	t.Helper()
	term, err := e.Open(t.Context(), folder, Command{}, testSize)
	if err != nil {
		t.Fatal(err)
	}
	return term
}

func typeIn(t *testing.T, term *Terminal, line string) {
	t.Helper()
	if n, err := term.Input([]byte(line + "\n")); err != nil || n != len(line)+1 {
		t.Fatalf("%d bytes taken: %v", n, err)
	}
}

func readAll(t *testing.T, term *Terminal) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var out strings.Builder
	var pos int64
	for {
		start, data, err := term.Read(ctx, pos)
		if errors.Is(err, io.EOF) {
			return out.String()
		}
		if err != nil {
			t.Fatalf("after %q: %v", out.String(), err)
		}
		out.Write(data)
		pos = start + int64(len(data))
	}
}

func readUntil(t *testing.T, term *Terminal, want string) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var out strings.Builder
	var pos int64
	for !strings.Contains(out.String(), want) {
		start, data, err := term.Read(ctx, pos)
		if err != nil {
			t.Fatalf("waiting for %q after %q: %v", want, out.String(), err)
		}
		out.Write(data)
		pos = start + int64(len(data))
	}
	return out.String()
}

func probed(t *testing.T, term *Terminal) probeReport {
	t.Helper()
	out := readAll(t, term)
	var report probeReport
	if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &report); err != nil {
		t.Fatalf("the probe said %q: %v", out, err)
	}
	return report
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func pidIn(t *testing.T, path string) int {
	t.Helper()
	var pid int
	eventually(t, "a process to say its number", func() bool {
		raw, err := os.ReadFile(path)
		if err != nil {
			return false
		}
		pid, err = strconv.Atoi(string(raw))
		return err == nil
	})
	t.Cleanup(func() {
		if alive(pid) {
			_ = syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	return pid
}

func alive(pid int) bool {
	now, err := processes()
	if err != nil {
		return true
	}
	for _, e := range now {
		if e.pid == pid {
			return !e.zombie
		}
	}
	return false
}
