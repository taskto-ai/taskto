package shellterm

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/ptyio"
	"taskto.ai/taskto/internal/winsec"
	"taskto.ai/taskto/internal/wintest"
)

func TestWindowsAShellIsTypedIntoResizedAndExits(t *testing.T) {
	e := newEngine(t, nil)
	before := consoleHosts(t)
	term := openHome(t, e)
	typeIn(t, term, "echo marker-%OS%")
	readUntil(t, term, "marker-Windows_NT")
	if err := term.Resize(ptyio.Size{Cols: 101, Rows: 33}); err != nil {
		t.Fatal(err)
	}
	typeIn(t, term, "mode con")
	readUntil(t, term, " 101")
	typeIn(t, term, "echo last-%OS%& exit")
	readUntil(t, term, "last-Windows_NT")
	<-term.Done()
	if term.Reason() != Exited {
		t.Fatalf("ended as %q", term.Reason())
	}
	eventually(t, "the console's own program to end", func() bool { return slices.Equal(before, consoleHosts(t)) })
}

func TestWindowsEveryShellOfTheListOpens(t *testing.T) {
	for _, name := range Shells {
		t.Run(name, func(t *testing.T) {
			program, err := ShellProgram(name)
			if err != nil && name == "pwsh" {
				t.Skip("PowerShell 7 isn't installed")
			}
			if err != nil {
				t.Fatal(err)
			}
			e := newEngine(t, func(c *Config) { c.Shell = func() (string, error) { return program, nil } })
			term := openHome(t, e)
			typeIn(t, term, "whoami /user")
			readUntil(t, term, "S-1-5-21-")
		})
	}
	for _, name := range []string{"", "bash", "cmd.exe", `C:\Windows\System32\cmd.exe`, "..\\cmd"} {
		if program, err := ShellProgram(name); err == nil {
			t.Errorf("%q is not on the list and gave %s", name, program)
		}
	}
}

func TestWindowsCtrlCStopsACommandAndNotTheShell(t *testing.T) {
	const ignore = 1
	if ok, _, err := setConsoleCtrlHandler.Call(0, ignore); ok == 0 {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _, _ = setConsoleCtrlHandler.Call(0, 0) })
	term := openHome(t, newEngine(t, nil))
	typeIn(t, term, "ping -t 127.0.0.1")
	readUntil(t, term, "TTL=")
	if _, err := term.Input([]byte{3}); err != nil {
		t.Fatal(err)
	}
	typeIn(t, term, "echo after-%OS%")
	readUntil(t, term, "after-Windows_NT")
}

func TestWindowsAShellHasTheAccountsOwnEnvironmentAndNoPrivilege(t *testing.T) {
	t.Setenv("TASKTO_PLANTED", "secret")
	t.Setenv("PATH", os.Getenv("PATH")+`;C:\planted`)
	e := newEngine(t, nil)
	term := openHome(t, e)
	out := filepath.Join(realDir(t), "report")
	typeIn(t, term, run("probe", out))
	var got probeReport
	if err := json.Unmarshal([]byte(written(t, out)), &got); err != nil {
		t.Fatal(err)
	}
	if got.Dir != e.cfg.Account.Home {
		t.Errorf("it started in %q, not %q", got.Dir, e.cfg.Account.Home)
	}
	if !slices.Equal(got.Privileges, []string{"23"}) || got.Admin {
		t.Errorf("privileges %v, administrator %t", got.Privileges, got.Admin)
	}
	env := strings.Join(got.Env, "\n")
	if strings.Contains(env, "TASKTO_PLANTED") || strings.Contains(env, `C:\planted`) {
		t.Errorf("the node's own environment reached the shell: %s", env)
	}
	for _, name := range []string{"USERPROFILE=", "SystemRoot=", "APPDATA=", "USERNAME="} {
		if !strings.Contains(env, name) {
			t.Errorf("the shell has no %s in %s", name, env)
		}
	}
}

func TestWindowsNoElevatedShell(t *testing.T) {
	e := newEngine(t, nil)
	elevated := windows.GetCurrentProcessToken().IsElevated()
	if err := ordinaryUser(); elevated && !errors.Is(err, ErrRoot) || !elevated && err != nil {
		t.Fatalf("elevated %t: %v", elevated, err)
	}
	e.guard = func() error { return ErrRoot }
	folder, err := OpenHome(e.cfg.Account)
	if err != nil {
		t.Fatal(err)
	}
	defer folder.Close()
	if _, err := e.Open(t.Context(), folder, Command{}, testSize); !errors.Is(err, ErrRoot) {
		t.Fatalf("opened anyway: %v", err)
	}
}

func TestWindowsNoSignInRunsInPlaceOfAShell(t *testing.T) {
	records := filepath.Join(realDir(t), "records")
	e := newEngine(t, func(c *Config) { c.Records = records })
	folder, err := OpenHome(e.cfg.Account)
	if err != nil {
		t.Fatal(err)
	}
	defer folder.Close()
	for _, agent := range signInAgents {
		command, err := SignIn(agent, 1)
		if err != nil {
			t.Fatal(err)
		}
		if term, err := e.Open(t.Context(), folder, command, testSize); !errors.Is(err, ErrKind) || term != nil {
			t.Fatalf("%s: opened %t, %v", agent, term != nil, err)
		}
	}
	if left, err := os.ReadDir(records); err != nil && !errors.Is(err, os.ErrNotExist) || len(left) != 0 {
		t.Errorf("records left: %v %v", left, err)
	}
	openHome(t, e)
}

func TestWindowsEndingEndsEverythingTheShellStarted(t *testing.T) {
	dir := realDir(t)
	term := openHome(t, newEngine(t, nil))
	typeIn(t, term, `start /b "" `+run("sleeper", filepath.Join(dir, "same")))
	typeIn(t, term, `start "" `+run("sleeper", filepath.Join(dir, "window")))
	typeIn(t, term, run("detach", filepath.Join(dir, "detached")))
	typeIn(t, term, run("breakaway", filepath.Join(dir, "breakaway")))
	var left []watched
	for _, name := range []string{"same", "window", "detached"} {
		left = append(left, watch(t, filepath.Join(dir, name)))
	}
	if said := written(t, filepath.Join(dir, "breakaway")); !strings.HasPrefix(said, "refused: ") {
		t.Errorf("a program left the terminal's job: %s", said)
	}
	for _, w := range left {
		if !w.alive() {
			t.Fatal("a program ended by itself")
		}
	}
	held, err := openJob(term.ID())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = windows.CloseHandle(held) }()
	term.End(Closed)
	for i, w := range left {
		w.ends(t, []string{"a program in the shell's console", "a program in a window of its own", "a detached program"}[i])
	}
}

func TestWindowsAnExitEndsWhatTheShellLeftBehind(t *testing.T) {
	path := filepath.Join(realDir(t), "child")
	term := openHome(t, newEngine(t, nil))
	typeIn(t, term, run("detach", path))
	child := watch(t, path)
	typeIn(t, term, "exit")
	<-term.Done()
	child.ends(t, "a program the shell left")
	if term.Reason() != Exited {
		t.Errorf("ended as %q", term.Reason())
	}
}

func startNode(t *testing.T, env ...string) (string, *exec.Cmd) {
	t.Helper()
	dir := realDir(t)
	cmd := exec.Command(testProgram(), "node", dir)
	cmd.Env = append(os.Environ(), env...)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	return dir, cmd
}

func TestWindowsAKilledNodeLeavesNoShell(t *testing.T) {
	dir, node := startNode(t)
	child := watch(t, filepath.Join(dir, "child"))
	if err := node.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the shell's program to end with the node", func() bool { return !child.alive() })
}

func TestWindowsTheStartSweepEndsATerminalThatKeptItsJobOpen(t *testing.T) {
	dir, node := startNode(t, "TASKTO_TEST_HOLD=1")
	child, holder := watch(t, filepath.Join(dir, "child")), watch(t, filepath.Join(dir, "held"))
	if err := node.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = node.Wait()
	time.Sleep(time.Second)
	if !child.alive() || !holder.alive() {
		t.Fatal("the job did not outlive its node, so the sweep has nothing to show")
	}
	other := openHome(t, newEngine(t, nil))
	records := filepath.Join(dir, "records")
	stranger := strings.Repeat("0", 32) + recordSuffix
	if err := os.WriteFile(filepath.Join(records, stranger), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Sweep(records); err != nil {
		t.Fatal(err)
	}
	child.ends(t, "the killed node's program")
	holder.ends(t, "the program that held the job")
	if left, err := os.ReadDir(records); err != nil || len(left) != 0 {
		t.Errorf("records left: %v %v", left, err)
	}
	typeIn(t, other, "echo still-%OS%")
	readUntil(t, other, "still-Windows_NT")
}

func TestWindowsARecordIsKeptOnlyWhileAShellRuns(t *testing.T) {
	records := filepath.Join(realDir(t), "records")
	term := openHome(t, newEngine(t, func(c *Config) { c.Records = records }))
	data, err := os.ReadFile(filepath.Join(records, term.ID()+recordSuffix))
	if err != nil || string(data) != "{}" {
		t.Fatalf("the record is %q %v", data, err)
	}
	term.End(Closed)
	if left, err := os.ReadDir(records); err != nil || len(left) != 0 {
		t.Errorf("records left: %v %v", left, err)
	}
}

func TestWindowsAJobNobodyElseMadeAndNobodyLoosens(t *testing.T) {
	owner, err := winsec.UserSID(windows.GetCurrentProcessToken())
	if err != nil {
		t.Fatal(err)
	}
	id := newID()
	job, err := newJob(id, owner)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = windows.CloseHandle(job) }()
	if second, err := newJob(id, owner); err == nil {
		t.Errorf("a taken name gave %v", second)
	}
	open := newID()
	taken, err := windows.UTF16PtrFromString(jobPrefix + open)
	if err != nil {
		t.Fatal(err)
	}
	squatter, err := windows.CreateJobObject(nil, taken)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = windows.CloseHandle(squatter) }()
	if second, err := newJob(open, owner); !errors.Is(err, errJobTaken) {
		t.Errorf("a job someone else made gave %v %v", second, err)
	}
	name, err := windows.UTF16PtrFromString(jobPrefix + id)
	if err != nil {
		t.Fatal(err)
	}
	const setAttributes, writeDAC = 0x0002, windows.WRITE_DAC
	for _, right := range []uintptr{setAttributes, writeDAC} {
		if h, _, err := openJobObject.Call(right, 0, uintptr(unsafe.Pointer(name))); h != 0 || !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			t.Errorf("right %#x: %v %v", right, h, err)
		}
	}
	if h, err := openJob(id); err != nil {
		t.Errorf("the sweep can't open it: %v", err)
	} else {
		_ = windows.CloseHandle(h)
	}
}

func TestWindowsAFolderThatIsNotTheAdmittedOneIsRefused(t *testing.T) {
	first, second := realDir(t), realDir(t)
	dir, err := os.Open(first)
	if err != nil {
		t.Fatal(err)
	}
	defer dir.Close()
	if path, release, err := holdPath(`\\?\`+second, dir); err == nil {
		release()
		t.Errorf("%s stood in for another folder", path)
	}
	for _, path := range []string{`\\?\UNC\localhost\share`, `\\localhost\share`, `C:\Windows`, ``} {
		if _, _, err := holdPath(path, dir); !errors.Is(err, ErrFolderGone) {
			t.Errorf("%q: %v", path, err)
		}
	}
	path, release, err := holdFolder(dir)
	if err != nil || path != first {
		t.Fatalf("%q %v", path, err)
	}
	_ = dir.Close()
	if err := os.Rename(first, first+"-moved"); err == nil {
		t.Error("the folder moved while a shell was starting in it")
	}
	release()
}

func TestWindowsAHomeOthersCanWriteIsRefused(t *testing.T) {
	home := realDir(t)
	account := testConfig(home).Account
	folder, err := OpenHome(account)
	if err != nil {
		t.Fatal(err)
	}
	_ = folder.Close()
	if out, err := exec.Command("icacls", home, "/grant", "*S-1-1-0:(OI)(CI)M").CombinedOutput(); err != nil {
		t.Fatalf("%s %v", out, err)
	}
	if folder, err := OpenHome(account); !errors.Is(err, ErrFolderGone) {
		_ = folder.Close()
		t.Fatalf("a home anyone can write opened: %v", err)
	}
}

func TestWindowsTheAccountIsThePersonsOwn(t *testing.T) {
	a, err := LookupAccount(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.EqualFold(a.Home, home) || filepath.Base(a.Shell) != "powershell.exe" {
		t.Errorf("%+v, home %s", a, home)
	}
	folder, err := OpenHome(a)
	if err != nil {
		t.Fatal(err)
	}
	_ = folder.Close()
}

func TestWindowsTheTestsRunAgainWithoutTheAdministratorsRights(t *testing.T) {
	if os.Getenv(againEnv) != "" || ordinaryUser() == nil {
		t.Skip("this process has no administrator's rights")
	}
	e := newEngine(t, nil)
	folder, err := OpenHome(e.cfg.Account)
	if err != nil {
		t.Fatal(err)
	}
	defer folder.Close()
	if term, err := e.Open(t.Context(), folder, Command{}, testSize); !errors.Is(err, ErrRoot) || term != nil {
		t.Fatalf("an elevated node opened a shell: %v", err)
	}
	cmd := exec.CommandContext(t.Context(), testProgram(), "-test.v", "-test.timeout=5m", "-test.run=^TestWindows")
	cmd.SysProcAttr = &syscall.SysProcAttr{Token: syscall.Token(wintest.Filtered(t))}
	cmd.Env = append(os.Environ(), againEnv+"=1")
	out, err := cmd.CombinedOutput()
	t.Logf("%s", out)
	if err != nil {
		t.Fatal(err)
	}
}

func descend(depth int, call func()) {
	if depth == 0 {
		call()
		return
	}
	descend(depth-1, call)
}

func TestWindowsEveryJobIsOneThatEndsWithTheNode(t *testing.T) {
	owner, err := winsec.UserSID(windows.GetCurrentProcessToken())
	if err != nil {
		t.Fatal(err)
	}
	query := kernel32.NewProc("QueryInformationJobObject")
	for depth := range 2000 {
		made := make(chan error)
		go descend(depth, func() {
			job, err := newJob(newID(), owner)
			if err == nil {
				var limits windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
				if ok, _, asked := query.Call(uintptr(job), windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), unsafe.Sizeof(limits), 0); ok == 0 {
					err = asked
				} else if limits.BasicLimitInformation.LimitFlags != windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE {
					err = errors.New("the job would outlive the node")
				}
				_ = windows.CloseHandle(job)
			}
			made <- err
		})
		if err := <-made; err != nil {
			t.Fatal(depth, err)
		}
	}
}
