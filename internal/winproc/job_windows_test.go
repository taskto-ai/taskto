package winproc_test

import (
	"bufio"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/winproc"
)

const childMode = "TASKTO_WINPROC_CHILD"

func TestMain(m *testing.M) {
	switch os.Getenv(childMode) {
	case "tree":
		grandchild := exec.Command(os.Args[0], "-test.run=^$")
		grandchild.Env = append(os.Environ(), childMode+"=sleep")
		if err := grandchild.Start(); err != nil {
			os.Exit(3)
		}
		os.Stdout.WriteString(strconv.Itoa(os.Getpid()) + " " + strconv.Itoa(grandchild.Process.Pid) + "\n")
		time.Sleep(time.Minute)
		os.Exit(0)
	case "sleep":
		time.Sleep(time.Minute)
		os.Exit(0)
	case "breakaway":
		escape := exec.Command(os.Args[0], "-test.run=^$")
		escape.Env = append(os.Environ(), childMode+"=sleep")
		escape.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_BREAKAWAY_FROM_JOB}
		if err := escape.Start(); err != nil {
			os.Stdout.WriteString("held\n")
			os.Exit(0)
		}
		_ = escape.Process.Kill()
		os.Stdout.WriteString("escaped\n")
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func child(mode string) *exec.Cmd {
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), childMode+"="+mode)
	return cmd
}

func startTree(t *testing.T, job *winproc.Job) (*exec.Cmd, int, int) {
	t.Helper()
	cmd := child("tree")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := winproc.Start(cmd, job); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	line, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatalf("reading the pids: %v", err)
	}
	fields := strings.Fields(line)
	if len(fields) != 2 {
		t.Fatalf("line = %q", line)
	}
	leader, _ := strconv.Atoi(fields[0])
	grandchild, _ := strconv.Atoi(fields[1])
	if leader != cmd.Process.Pid || !winproc.Running(leader) || !winproc.Running(grandchild) {
		t.Fatalf("leader %d (pid %d) and grandchild %d must be running", leader, cmd.Process.Pid, grandchild)
	}
	return cmd, leader, grandchild
}

func ended(pid int) bool { return winproc.WaitFor(pid, 15*time.Second) }

func TestAJobKillsOnCloseAndCarriesTheUILimits(t *testing.T) {
	job, err := winproc.NewJob(winproc.Limits{UI: winproc.CLIUILimits, ActiveProcesses: 64, JobMemoryBytes: 1 << 30})
	if err != nil {
		t.Fatal(err)
	}
	defer job.Close()
	info, ui, err := job.Limits()
	if err != nil {
		t.Fatal(err)
	}
	flags := info.BasicLimitInformation.LimitFlags
	if flags&windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE == 0 {
		t.Error("the job doesn't kill on close")
	}
	if flags&(windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK|windows.JOB_OBJECT_LIMIT_SILENT_BREAKAWAY_OK) != 0 {
		t.Errorf("the job allows a breakaway: %#x", flags)
	}
	if flags&windows.JOB_OBJECT_LIMIT_ACTIVE_PROCESS == 0 || info.BasicLimitInformation.ActiveProcessLimit != 64 {
		t.Errorf("the active process limit is %d (flags %#x)", info.BasicLimitInformation.ActiveProcessLimit, flags)
	}
	if flags&windows.JOB_OBJECT_LIMIT_JOB_MEMORY == 0 || info.JobMemoryLimit != 1<<30 {
		t.Errorf("the memory limit is %d", info.JobMemoryLimit)
	}
	if ui != winproc.CLIUILimits {
		t.Errorf("ui limits = %#x, want %#x", ui, winproc.CLIUILimits)
	}
	if ui&windows.JOB_OBJECT_UILIMIT_READCLIPBOARD != 0 {
		t.Error("reading the clipboard must stay allowed")
	}
}

func TestAJobForABrowserCarriesNoUILimit(t *testing.T) {
	job, err := winproc.NewJob(winproc.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	defer job.Close()
	if _, ui, err := job.Limits(); err != nil || ui != 0 {
		t.Fatalf("ui = %#x, err = %v", ui, err)
	}
}

func TestClosingTheNodesHandleEndsTheChildAndTheGrandchild(t *testing.T) {
	job, err := winproc.NewJob(winproc.Limits{UI: winproc.CLIUILimits})
	if err != nil {
		t.Fatal(err)
	}
	_, leader, grandchild := startTree(t, job)
	if err := job.Close(); err != nil {
		t.Fatal(err)
	}
	if !ended(leader) || !ended(grandchild) {
		t.Fatalf("the tree outlived the job's handle (leader running: %v, grandchild running: %v)", winproc.Running(leader), winproc.Running(grandchild))
	}
}

func TestACommandCannotBreakAwayFromItsJob(t *testing.T) {
	job, err := winproc.NewJob(winproc.Limits{UI: winproc.CLIUILimits})
	if err != nil {
		t.Fatal(err)
	}
	defer job.Close()
	cmd := child("breakaway")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := winproc.Start(cmd, job); err != nil {
		t.Fatal(err)
	}
	line, _ := bufio.NewReader(out).ReadString('\n')
	_ = cmd.Wait()
	if strings.TrimSpace(line) != "held" {
		t.Fatalf("the child said %q", line)
	}
}

func TestStopEndsTheWholeTreeAfterTheGrace(t *testing.T) {
	job, err := winproc.NewJob(winproc.Limits{UI: winproc.CLIUILimits})
	if err != nil {
		t.Fatal(err)
	}
	defer job.Close()
	_, leader, grandchild := startTree(t, job)
	began := time.Now()
	if err := winproc.Stop(job, leader, 200*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if !ended(leader) || !ended(grandchild) {
		t.Fatal("the tree is still running")
	}
	if time.Since(began) > 14*time.Second {
		t.Fatalf("stopping took %v", time.Since(began))
	}
}

func TestTheProcessStartTimeAndTheWait(t *testing.T) {
	own, err := winproc.StartTime(os.Getpid())
	if err != nil || own == "" {
		t.Fatalf("own start time = %q, %v", own, err)
	}
	if again, _ := winproc.StartTime(os.Getpid()); again != own {
		t.Fatalf("the start time changed: %q then %q", own, again)
	}
	cmd := child("sleep")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	other, err := winproc.StartTime(cmd.Process.Pid)
	if err != nil || other == own {
		t.Fatalf("child start time = %q (own %q), %v", other, own, err)
	}
	if winproc.WaitFor(cmd.Process.Pid, 50*time.Millisecond) {
		t.Fatal("a running process reported as ended")
	}
	_ = cmd.Process.Kill()
	if !winproc.Wait(cmd.Process.Pid) {
		t.Fatal("waiting for a killed process failed")
	}
	_ = cmd.Wait()
	if winproc.Wait(0x7ffffff0) || winproc.Running(0x7ffffff0) {
		t.Fatal("a process that doesn't exist was reported")
	}
}

func TestTheInstanceChangesOnlyWithTheProcess(t *testing.T) {
	id := winproc.Instance()
	if id == "" || !strings.Contains(id, ".") || winproc.Instance() != id {
		t.Fatalf("instance = %q", id)
	}
}

func TestACommandRunsUnderARestrictedTokenInTheJob(t *testing.T) {
	token, err := winproc.RestrictedToken()
	if err != nil {
		t.Fatal(err)
	}
	defer token.Close()
	job, err := winproc.NewJob(winproc.Limits{UI: winproc.CLIUILimits})
	if err != nil {
		t.Fatal(err)
	}
	defer job.Close()
	cmd := exec.Command(os.Getenv("SystemRoot")+`\System32\cmd.exe`, "/c", "exit 7")
	winproc.Prepare(cmd, token)
	if err := winproc.Start(cmd, job); err != nil {
		t.Fatal(err)
	}
	err = cmd.Wait()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 7 {
		t.Fatalf("wait = %v", err)
	}
}

func TestAStartThatFailsLeavesNothingRunning(t *testing.T) {
	job, err := winproc.NewJob(winproc.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	_ = job.Close()
	cmd := child("sleep")
	if err := winproc.Start(cmd, job); err == nil {
		t.Fatal("a closed job accepted a process")
	}
	if cmd.Process != nil && winproc.Running(cmd.Process.Pid) {
		t.Fatal("the process is still running")
	}
}
