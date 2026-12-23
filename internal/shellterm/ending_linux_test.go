package shellterm

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"
)

const endsDetached = true

func parentDeathSignal() int {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var sig int32
	if unix.Prctl(unix.PR_GET_PDEATHSIG, uintptr(unsafe.Pointer(&sig)), 0, 0, 0) != nil {
		return -1
	}
	return int(sig)
}

func TestTheShellDiesWithItsHelper(t *testing.T) {
	t.Parallel()
	e := newEngine(t, func(c *Config) { c.Account.Shell = probeShell(t) })
	if report := probed(t, openHome(t, e)); report.DeathSignal != int(syscall.SIGKILL) {
		t.Fatalf("the shell gets signal %d when its helper dies", report.DeathSignal)
	}
}

func TestAScopeThatCannotBeReadIsNotTakenForAnEmptyOne(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads everything")
	}
	before := cgroupRoot
	cgroupRoot = t.TempDir()
	defer func() { cgroupRoot = before }()
	id := newID()
	dir := filepath.Join(cgroupRoot, scopeName(id))
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "cgroup.procs"), nil, 0o000); err != nil {
		t.Fatal(err)
	}
	if err := killScope(id, "/"+scopeName(id)); err == nil {
		t.Fatal("a scope nobody could read counts as ended")
	}
	if err := killScope(id, "/gone/"+scopeName(id)); err != nil {
		t.Fatalf("a scope that is gone: %v", err)
	}
}

func TestTheShellCanGainNoPrivilege(t *testing.T) {
	t.Parallel()
	e := newEngine(t, func(c *Config) { c.Account.Shell = probeShell(t) })
	if report := probed(t, openHome(t, e)); report.NoNewPrivs != "1" {
		t.Fatalf("NoNewPrivs is %q in the shell", report.NoNewPrivs)
	}
}

func TestTheHelperRefusesToRunAsRoot(t *testing.T) {
	t.Parallel()
	control, child, err := controlPair()
	if err != nil {
		t.Fatal(err)
	}
	defer control.Close()
	cmd := exec.Command(testProgram(), HelperArg)
	cmd.ExtraFiles = []*os.File{child}
	if os.Getuid() != 0 {
		cmd.SysProcAttr = &syscall.SysProcAttr{
			Cloneflags:  syscall.CLONE_NEWUSER,
			UidMappings: []syscall.SysProcIDMap{{ContainerID: 0, HostID: os.Getuid(), Size: 1}},
		}
	}
	err = cmd.Start()
	_ = child.Close()
	if err != nil {
		t.Skipf("no user namespace here: %v", err)
	}
	defer func() { _ = cmd.Process.Kill() }()
	_ = control.SetDeadline(time.Now().Add(10 * time.Second))
	var said answer
	if err := json.NewDecoder(control).Decode(&said); err != nil || said.Refused != refusedRoot {
		t.Fatalf("a helper running as root said %+v, %v", said, err)
	}
	if _ = cmd.Wait(); cmd.ProcessState.ExitCode() != exitRefused {
		t.Fatalf("it exited with %d", cmd.ProcessState.ExitCode())
	}
}

func TestADetachedProgramEndsWithTheTerminal(t *testing.T) {
	t.Parallel()
	e := newEngine(t, nil)
	term := openHome(t, e)
	pid := startIn(t, term, "detach", "")
	term.End(Closed)
	if alive(pid) {
		t.Fatal("a program that left its session and its parent still runs")
	}
}

func TestADetachedProgramOutlivesAKilledHelperOnlyWithoutAScope(t *testing.T) {
	t.Parallel()
	e := newEngine(t, nil)
	term := openHome(t, e)
	learnShell(t, term)
	pid := startIn(t, term, "detach", "")
	helper := helperOf(t, term.shellForTest(t))
	eventually(t, "the program to lose its parent", func() bool { return helperOf(t, pid) == helper })
	_ = syscall.Kill(helper, syscall.SIGKILL)
	<-term.Done()
	if !alive(pid) {
		t.Fatal("the limit this test documents no longer holds: say so where the terminal's ending is described")
	}
}

func userScope(t *testing.T) string {
	t.Helper()
	const program = "/usr/bin/systemd-run"
	if err := exec.Command(program, "--user", "--scope", "--quiet", "--collect", "--", "/bin/true").Run(); err != nil {
		if os.Getenv("TASKTO_SHELLTERM_SCOPE_IT") != "" {
			t.Fatalf("no user service manager: %v", err)
		}
		t.Skipf("no user service manager here: %v", err)
	}
	return program
}

func TestARealScopeEndsADetachedProgramEvenWhenTheHelperWasKilled(t *testing.T) {
	t.Parallel()
	scope := userScope(t)
	e := newEngine(t, func(c *Config) { c.Scope = scope })
	term := openHome(t, e)
	learnShell(t, term)
	pid := startIn(t, term, "detach", "")
	raw, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cgroup")
	if err != nil || !strings.Contains(string(raw), "/"+scopeName(term.id)) {
		t.Fatalf("the program's control group is %q, %v", raw, err)
	}
	_ = syscall.Kill(helperOf(t, term.shellForTest(t)), syscall.SIGKILL)
	<-term.Done()
	if alive(pid) {
		t.Fatal("the detached program outlived the terminal's scope")
	}
}

func TestAScopeThatCannotBeMadeLeavesADirectStart(t *testing.T) {
	t.Parallel()
	dir := realDir(t)
	record := filepath.Join(dir, "asked")
	good, bad := filepath.Join(dir, "good"), filepath.Join(dir, "bad")
	through := "#!/bin/sh\necho \"$@\" >> " + record + "\nwhile [ \"$1\" != \"--\" ]; do shift; done\nshift\nexec \"$@\"\n"
	if err := os.WriteFile(good, []byte(through), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bad, []byte("#!/bin/sh\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	for _, scope := range []string{good, bad} {
		e := newEngine(t, func(c *Config) { c.Scope = scope })
		term := openHome(t, e)
		typeIn(t, term, "printf 'it-%s\\n' runs; exit")
		if out := readAll(t, term); !strings.Contains(out, "it-runs") {
			t.Fatalf("output %q", out)
		}
		if scope == good {
			want := "--user --scope --quiet --collect --unit=" + scopeName(term.id) + " -- " + testProgram() + " " + HelperArg + "\n"
			if raw, _ := os.ReadFile(record); string(raw) != want {
				t.Fatalf("the scope was asked for with %q, want %q", raw, want)
			}
		}
	}
}

func TestOnlyTheTerminalsOwnScopeIsEnded(t *testing.T) {
	victim := exec.Command(testProgram(), "sleeper", filepath.Join(t.TempDir(), "pid"))
	if err := victim.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = victim.Process.Kill(); _ = victim.Wait() })
	before := cgroupRoot
	cgroupRoot = t.TempDir()
	defer func() { cgroupRoot = before }()
	id := newID()
	for _, leaf := range []string{scopeName(id), scopeName("other"), "app.slice"} {
		dir := filepath.Join(cgroupRoot, "user.slice", leaf, "below")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "cgroup.procs"), []byte(strconv.Itoa(victim.Process.Pid)+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, cgroup := range []string{"", "/", "/user.slice/app.slice", "/user.slice/" + scopeName("other"), "user.slice/" + scopeName(id), "/user.slice/../user.slice/" + scopeName(id)} {
		if err := killScope(id, cgroup); err != nil {
			t.Fatal(err)
		}
	}
	if !alive(victim.Process.Pid) {
		t.Fatal("a program outside the terminal's scope was ended")
	}
	_ = killScope(id, "/user.slice/"+scopeName(id))
	if alive(victim.Process.Pid) {
		t.Fatal("the scope's program still runs")
	}
}
