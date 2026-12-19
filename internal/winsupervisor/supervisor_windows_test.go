package winsupervisor

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"

	"taskto.ai/taskto/internal/winsec"
	"taskto.ai/taskto/internal/wintest"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestSignInSelection(t *testing.T) {
	rows := []windows.WTS_SESSION_INFO{{SessionID: 0, State: windows.WTSActive}, {SessionID: 1, State: windows.WTSListen}, {SessionID: 2, State: windows.WTSActive}, {SessionID: 4, State: windows.WTSDisconnected}, {SessionID: 3, State: windows.WTSActive}}
	query := func(id uint32) (Session, error) {
		if id < 2 {
			t.Fatal(id)
		}
		if id == 2 {
			return Session{}, ErrSession
		}
		return Session{ID: id, Logon: "signed in"}, nil
	}
	for _, tt := range []struct {
		prev Session
		want uint32
	}{{Session{}, 3}, {Session{ID: 4, Logon: "signed in"}, 4}, {Session{ID: 4, Logon: "signed out"}, 3}} {
		if got := selectSession(rows, query, tt.prev); got.ID != tt.want {
			t.Fatal(got, tt)
		}
	}
	if _, err := logon(0, nil, 0); err == nil {
		t.Fatal("session zero")
	}
	if err := Run(nil, nil); err == nil {
		t.Fatal("started as a service")
	}
}

func TestSupervisorSessionChanges(t *testing.T) {
	var id atomic.Int32
	events := make(chan string, 10)
	s := service{
		find: func(Session) Session {
			i := id.Load()
			if i == 0 {
				return Session{}
			}
			return Session{ID: 1, Logon: strconv.Itoa(int(i))}
		},
		run: func(ctx context.Context, s Session) {
			events <- "start " + s.Logon
			<-ctx.Done()
			events <- "stop " + s.Logon
		},
	}
	req := make(chan svc.ChangeRequest)
	status := make(chan svc.Status, 10)
	done := make(chan struct{})
	go func() { defer close(done); s.Execute(nil, req, status) }()
	defer close(req)
	if (<-status).State != svc.StartPending || (<-status).State != svc.Running {
		t.Fatal("bad service status")
	}
	want := func(value string) {
		t.Helper()
		select {
		case got := <-events:
			if got != value {
				t.Fatalf("got %q, want %q", got, value)
			}
		case <-time.After(3 * time.Second):
			t.Fatal("missing", value)
		}
	}
	change := func(i int32) { id.Store(i); req <- svc.ChangeRequest{Cmd: svc.SessionChange} }
	change(1)
	want("start 1")
	change(1)
	change(2)
	want("stop 1")
	want("start 2")
	change(0)
	want("stop 2")
	change(3)
	want("start 3")
	req <- svc.ChangeRequest{Cmd: svc.Stop}
	want("stop 3")
	if (<-status).State != svc.StopPending {
		t.Fatal("no shutdown")
	}
	<-done
}

func TestRestartDelay(t *testing.T) {
	var delay time.Duration
	for _, seconds := range []time.Duration{1, 2, 4, 8, 16, 30, 30} {
		delay = restartDelay(delay, time.Second)
		if delay != seconds*time.Second {
			t.Fatal(delay)
		}
	}
	if restartDelay(delay, time.Minute) != time.Second {
		t.Fatal("did not reset")
	}
}

func TestBootEvidence(t *testing.T) {
	owner, err := winsec.UserSID(windows.GetCurrentProcessToken())
	must(t, err)
	path := `Software\taskto-test-` + rand.Text()
	key, exists, err := registry.CreateKey(registry.CURRENT_USER, path, registry.ALL_ACCESS)
	must(t, err)
	if exists {
		t.Fatal("test key exists")
	}
	defer func() {
		_ = registry.DeleteKey(key, "running")
		_ = key.Close()
		must(t, registry.DeleteKey(registry.CURRENT_USER, path))
	}()
	for _, want := range []string{"gone", "unknown", "unknown"} {
		got, err := mark(key, "running", owner.String())
		must(t, err)
		if got != want {
			t.Fatal(got, want)
		}
	}
	runKey, err := registry.OpenKey(key, "running", windows.READ_CONTROL)
	must(t, err)
	defer runKey.Close()
	policy := winsec.Private{Owner: owner, Gate: true}
	must(t, policy.CheckKey(windows.Handle(runKey)))
	other, err := windows.CreateWellKnownSid(windows.WinLocalServiceSid)
	must(t, err)
	policy.Owner = other
	if err := policy.CheckKey(windows.Handle(runKey)); !errors.Is(err, winsec.ErrAccess) {
		t.Fatal("wrong owner", err)
	}
	if got, err := mark(0, "running", owner.String()); err == nil || got != "" {
		t.Fatal("could not create key", got, err)
	}
}

const processCommandLineInformation = 60

func TestProbe(t *testing.T) {
	if os.Getenv("TASKTO_PROBE_PID") == "" {
		return
	}
	pid, err := strconv.ParseUint(os.Getenv("TASKTO_PROBE_PID"), 10, 32)
	must(t, err)
	tid, err := strconv.ParseUint(os.Getenv("TASKTO_PROBE_TID"), 10, 32)
	must(t, err)
	for _, right := range []uint32{windows.PROCESS_VM_WRITE, windows.PROCESS_VM_READ, windows.PROCESS_DUP_HANDLE, windows.PROCESS_TERMINATE, windows.PROCESS_QUERY_LIMITED_INFORMATION, windows.PROCESS_QUERY_INFORMATION, windows.PROCESS_ALL_ACCESS, windows.WRITE_DAC} {
		h, err := windows.OpenProcess(right, false, uint32(pid))
		if err == nil {
			_ = windows.CloseHandle(h)
		}
		if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			t.Fatal("process", right, err)
		}
	}
	for _, right := range []uint32{windows.THREAD_SUSPEND_RESUME, windows.THREAD_SET_CONTEXT, windows.THREAD_TERMINATE, windows.WRITE_DAC} {
		h, err := windows.OpenThread(right, false, uint32(tid))
		if err == nil {
			_ = windows.CloseHandle(h)
		}
		if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			t.Fatal("thread", right, err)
		}
	}
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	must(t, err)
	defer func() { _ = windows.CloseHandle(h) }()
	var line [4096]byte
	var n uint32
	if status := windows.NtQueryInformationProcess(h, processCommandLineInformation, unsafe.Pointer(&line[0]), uint32(len(line)), &n); status == nil {
		t.Fatal("the command line was read with the only right the person has")
	}
}

func TestProtectedBeforeResume(t *testing.T) {
	exe, err := os.Executable()
	must(t, err)
	filtered := wintest.Filtered(t)
	person, err := winsec.UserSID(filtered)
	must(t, err)
	gate, err := windows.CreateWellKnownSid(windows.WinLocalServiceSid)
	must(t, err)
	if _, _, err := security(person, person); err == nil {
		t.Fatal("shared account")
	}
	pi, err := suspended(filtered, person, gate, exe, []string{"-test.run=^TestProbe$"}, "", 0)
	must(t, err)
	defer stopProcess(pi)
	cmd := exec.CommandContext(t.Context(), exe, "-test.run=^TestProbe$")
	cmd.SysProcAttr = &syscall.SysProcAttr{Token: syscall.Token(filtered)}
	cmd.Env = []string{"SystemRoot=" + os.Getenv("SystemRoot"), fmt.Sprintf("TASKTO_PROBE_PID=%d", pi.ProcessId), fmt.Sprintf("TASKTO_PROBE_TID=%d", pi.ThreadId)}
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatal(err, string(out))
	}
	count, err := windows.ResumeThread(pi.Thread)
	must(t, err)
	if count != 1 {
		t.Fatal(count)
	}
	result, err := windows.WaitForSingleObject(pi.Process, 15000)
	must(t, err)
	if result != windows.WAIT_OBJECT_0 {
		t.Fatal(result)
	}
	var exit uint32
	must(t, windows.GetExitCodeProcess(pi.Process, &exit))
	if exit != 0 {
		diagnoseLaunch(t, filtered, person, gate, exe)
		t.Fatalf("protected child exited with %#x", exit)
	}
}

func diagnoseLaunch(t *testing.T, source windows.Token, person, gate *windows.SID, exe string) {
	proc, thread, err := security(person, gate)
	must(t, err)
	protected, err := protectedToken(source, thread)
	must(t, err)
	defer protected.Close()
	for _, trial := range []struct {
		name            string
		token           windows.Token
		process, thread *windows.SecurityAttributes
	}{{"unmodified", source, nil, nil}, {"process", source, proc, nil}, {"primary thread", source, nil, thread}, {"token default", protected, nil, nil}, {"process and primary thread", source, proc, thread}} {
		var pi windows.ProcessInformation
		var si windows.StartupInfo
		si.Cb = uint32(unsafe.Sizeof(si))
		line := windows.StringToUTF16Ptr(windows.ComposeCommandLine([]string{exe, "-test.run=^TestProbe$"}))
		env := append(windows.StringToUTF16("SystemRoot="+os.Getenv("SystemRoot")), 0)
		flags := uint32(windows.CREATE_SUSPENDED | windows.CREATE_UNICODE_ENVIRONMENT | windows.DETACHED_PROCESS)
		if err := windows.CreateProcessAsUser(trial.token, windows.StringToUTF16Ptr(exe), line, trial.process, trial.thread, false, flags, &env[0], nil, &si, &pi); err != nil {
			t.Log(trial.name, err)
			continue
		}
		defer stopProcess(pi)
		_, err := windows.ResumeThread(pi.Thread)
		must(t, err)
		_, err = windows.WaitForSingleObject(pi.Process, 5000)
		must(t, err)
		var code uint32
		must(t, windows.GetExitCodeProcess(pi.Process, &code))
		t.Logf("%s exit %#x", trial.name, code)
	}
}
