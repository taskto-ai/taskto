package winsupervisor

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/privcheck"
	"taskto.ai/taskto/internal/winpipe"
	"taskto.ai/taskto/internal/winsec"
	"taskto.ai/taskto/internal/wintest"
)

func TestMain(m *testing.M) { os.Exit(wintest.Main(m)) }

func TestS4USubmissionIsOneBlockWithItsOwnStrings(t *testing.T) {
	buf, length, err := buildS4U("taskto-node", "HOST")
	must(t, err)
	base := uintptr(unsafe.Pointer(&buf[0]))
	logon := (*s4uLogon)(unsafe.Pointer(&buf[0]))
	if logon.MessageType != msv1S4ULogon || logon.Flags != 0 || uintptr(length) > uintptr(len(buf))*8 {
		t.Fatalf("%+v %d", logon, length)
	}
	for _, s := range []struct {
		field unicodeString
		want  string
	}{{logon.Principal, "taskto-node"}, {logon.Domain, "HOST"}} {
		at := uintptr(unsafe.Pointer(s.field.Buffer))
		if at < base+unsafe.Sizeof(*logon) || at+uintptr(s.field.Length) > base+uintptr(length) {
			t.Fatalf("%q lies outside the block", s.want)
		}
		if got := windows.UTF16ToString(unsafe.Slice(s.field.Buffer, s.field.Length/2)); got != s.want {
			t.Fatalf("%q != %q", got, s.want)
		}
	}
	for _, bad := range [][2]string{{"", "HOST"}, {"user", ""}, {"us\x00er", "HOST"}, {strings.Repeat("a", 300), "HOST"}} {
		if _, _, err := buildS4U(bad[0], bad[1]); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestGateArgumentsNameThePipeAndThePerson(t *testing.T) {
	person, err := windows.StringToSid("S-1-5-21-1-2-3-1001")
	must(t, err)
	got := gateArguments(person)(gateHandles{4, 8, 12, 16})
	want := "node gate --person S-1-5-21-1-2-3-1001 --request 4 --reply 8 --ready 12 --boot 16"
	if strings.Join(got, " ") != want {
		t.Fatal(got)
	}
}

func sharedProgram(t *testing.T) string {
	t.Helper()
	root, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	must(t, err)
	dir, err := os.MkdirTemp(root, "taskto-test-")
	must(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	exe, err := os.Executable()
	must(t, err)
	data, err := os.ReadFile(exe)
	must(t, err)
	program := filepath.Join(dir, "test.exe")
	must(t, os.WriteFile(program, data, 0o755))
	return program
}

func as(t *testing.T, token windows.Token, f func()) {
	t.Helper()
	var impersonation windows.Token
	must(t, windows.DuplicateTokenEx(token, windows.TOKEN_IMPERSONATE|windows.TOKEN_QUERY, nil, windows.SecurityImpersonation, windows.TokenImpersonation, &impersonation))
	defer impersonation.Close()
	done := make(chan struct{})
	go func() {
		defer close(done)
		runtime.LockOSThread()
		if err := windows.SetThreadToken(nil, impersonation); err != nil {
			t.Error(err)
			return
		}
		f()
		if err := windows.RevertToSelf(); err != nil {
			panic(err)
		}
		runtime.UnlockOSThread()
	}()
	<-done
}

func openable(pid uint32, access uint32) error {
	h, err := windows.OpenProcess(access, false, pid)
	if err == nil {
		_ = windows.CloseHandle(h)
	}
	return err
}

func TestGateChild(t *testing.T) {
	args := flag.Args()
	if len(args) == 0 {
		return
	}
	var request, reply, ready, boot uint64
	var gate string
	var sentinel uint64
	set := flag.NewFlagSet("child", flag.ContinueOnError)
	set.Uint64Var(&request, "request", 0, "")
	set.Uint64Var(&reply, "reply", 0, "")
	set.Uint64Var(&ready, "ready", 0, "")
	set.Uint64Var(&boot, "boot", 0, "")
	set.StringVar(&gate, "gate", "", "")
	set.Uint64Var(&sentinel, "sentinel", 0, "")
	must(t, set.Parse(args))
	replies := os.NewFile(uintptr(reply), "reply")
	fail := func(format string, a ...any) {
		_, _ = fmt.Fprintf(replies, "FAIL "+format+"\n", a...)
		t.Fatalf(format, a...)
	}
	token := windows.GetCurrentProcessToken()
	sid, err := winsec.UserSID(token)
	if err != nil || sid.String() != gate {
		fail("running as %v (%v), want %s", sid, err, gate)
	}
	if session, err := privcheck.Session(token); err != nil || session != 0 {
		fail("session %d (%v)", session, err)
	}
	if privcheck.Administrator(token) {
		fail("an administrator")
	}
	if err := privcheck.Ordinary(token); err != nil {
		fail("the token is not an ordinary one: %v", err)
	}
	if state, err := windows.WaitForSingleObject(windows.Handle(sentinel), 0); err == nil && state == windows.WAIT_OBJECT_0 {
		fail("the handle that was not listed was inherited")
	}
	if _, err := os.NewFile(uintptr(request), "request").Stat(); err != nil {
		fail("request pipe: %v", err)
	}
	if _, err := os.NewFile(uintptr(ready), "ready").Write([]byte{1}); err != nil {
		fail("ready pipe: %v", err)
	}
	bootFile := os.NewFile(uintptr(boot), "boot")
	if _, err := winpipe.ReadName(bootFile); err != nil {
		fail("name: %v", err)
	}
	id, err := winpipe.ReadBootstrap(bootFile)
	if err != nil {
		fail("bootstrap: %v", err)
	}
	_, _ = fmt.Fprintf(replies, "%d %s %d\n", id.PID, id.SID, id.Session)
	_, _ = io.Copy(io.Discard, os.NewFile(uintptr(request), "request"))
}

func TestGateStartsAsItsAccountWithTheInheritedPipes(t *testing.T) {
	if wintest.RunAsSystem(t) {
		return
	}
	gate, person := wintest.NewAccount(t, "tg"), wintest.NewAccount(t, "tp")
	wintest.SetRights(t, gate.SID, true, append(wintest.DenyLogon, wintest.BatchLogon)...)
	program := sharedProgram(t)
	inheritable := windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), InheritHandle: 1}
	sentinel, err := windows.CreateEvent(&inheritable, 1, 1, nil)
	must(t, err)
	defer func() { _ = windows.CloseHandle(sentinel) }()
	token, err := gateToken(gate.SID)
	must(t, err)
	defer token.Close()
	if user, err := winsec.UserSID(token); err != nil || !user.Equals(gate.SID) {
		t.Fatalf("the token is for %v (%v)", user, err)
	}
	started, err := startGate(token, person.SID, gate.SID, program, winpipe.NewName(), func(h gateHandles) []string {
		return append([]string{"-test.run=^TestGateChild$", "--", "--gate", gate.SID.String(), "--sentinel", strconv.FormatUint(uint64(sentinel), 10)}, h.args()...)
	})
	must(t, err)
	defer started.Stop()
	replies := bufio.NewReader(started.Reply)
	line := make(chan string, 1)
	go func() {
		text, _ := replies.ReadString('\n')
		line <- text
	}()
	if err := started.AwaitReady(t.Context()); err != nil {
		select {
		case text := <-line:
			t.Fatalf("the gate was not ready: %v: %s", err, text)
		case <-time.After(2 * time.Second):
			t.Fatalf("the gate was not ready: %v", err)
		}
	}
	if !started.ID.SID.Equals(gate.SID) || started.ID.Session != 0 {
		t.Fatalf("identity %+v", started.ID)
	}
	personToken := person.Logon(t)
	as(t, personToken, func() {
		if err := openable(started.ID.PID, windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE); err != nil {
			t.Errorf("the node cannot check the gate: %v", err)
		}
		h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, started.ID.PID)
		if err != nil {
			return
		}
		defer func() { _ = windows.CloseHandle(h) }()
		var query windows.Token
		if err := windows.OpenProcessToken(h, windows.TOKEN_QUERY, &query); err != nil {
			t.Errorf("the node cannot read the gate's token: %v", err)
			return
		}
		_ = query.Close()
		for _, right := range []uint32{windows.PROCESS_TERMINATE, windows.PROCESS_VM_WRITE, windows.PROCESS_DUP_HANDLE, windows.PROCESS_VM_READ} {
			if err := openable(started.ID.PID, right); err == nil {
				t.Errorf("the person opened the gate for %#x", right)
			}
		}
	})
	self, err := winpipe.Describe(windows.CurrentProcess(), windows.GetCurrentProcessToken())
	must(t, err)
	self.SID = person.SID
	self.Session = 3
	must(t, started.Publish(t.Context(), self))
	select {
	case text := <-line:
		if want := fmt.Sprintf("%d %s 3\n", self.PID, person.SID); text != want {
			t.Fatalf("the gate read %q, want %q", text, want)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the gate did not answer")
	}
	started.Stop()
	select {
	case <-started.Exited():
	default:
		t.Fatal("the gate outlived its stop")
	}
	if err := openable(started.ID.PID, windows.SYNCHRONIZE); err == nil {
		t.Log("the stopped gate's process object is still referenced")
	}
}

func runAs(t *testing.T, token windows.Token, program string, args []string, env []string) uint32 {
	t.Helper()
	line, err := windows.UTF16FromString(windows.ComposeCommandLine(append([]string{program}, args...)))
	must(t, err)
	var block []uint16
	for _, e := range append([]string{"SystemRoot=" + os.Getenv("SystemRoot")}, env...) {
		u, err := windows.UTF16FromString(e)
		must(t, err)
		block = append(block, u...)
	}
	block = append(block, 0)
	var si windows.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi windows.ProcessInformation
	must(t, windows.CreateProcessAsUser(token, windows.StringToUTF16Ptr(program), &line[0], nil, nil, false, windows.CREATE_UNICODE_ENVIRONMENT|windows.DETACHED_PROCESS, &block[0], windows.StringToUTF16Ptr(filepath.Dir(program)), &si, &pi))
	defer func() { _ = windows.CloseHandle(pi.Thread) }()
	defer func() { _ = windows.CloseHandle(pi.Process) }()
	state, err := windows.WaitForSingleObject(pi.Process, 30000)
	must(t, err)
	if state != windows.WAIT_OBJECT_0 {
		_ = windows.TerminateProcess(pi.Process, 1)
		t.Fatal("the child did not finish")
	}
	var code uint32
	must(t, windows.GetExitCodeProcess(pi.Process, &code))
	return code
}

func TestPersonsOwnChildCannotOpenTheNode(t *testing.T) {
	if wintest.RunAsSystem(t) {
		return
	}
	gate, person := wintest.NewAccount(t, "tg"), wintest.NewAccount(t, "tp")
	program := sharedProgram(t)
	personToken := person.Logon(t)
	gateTokenValue := gate.Logon(t)
	node, err := suspended(personToken, person.SID, gate.SID, program, []string{"-test.run=^TestProbe$"}, "", 0)
	must(t, err)
	defer stopProcess(node)
	env := []string{"TASKTO_PROBE_PID=" + strconv.Itoa(int(node.ProcessId)), "TASKTO_PROBE_TID=" + strconv.Itoa(int(node.ThreadId))}
	if code := runAs(t, personToken, program, []string{"-test.run=^TestProbe$"}, env); code != 0 {
		t.Fatalf("a child of the person's own token opened the node, or the probe failed: exit %#x", code)
	}
	as(t, gateTokenValue, func() {
		if err := openable(node.ProcessId, windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE); err != nil {
			t.Errorf("the gate cannot read the node's creation time: %v", err)
		}
	})
	var created, exit, kernel, user windows.Filetime
	must(t, windows.GetProcessTimes(node.Process, &created, &exit, &kernel, &user))
	if created == (windows.Filetime{}) {
		t.Fatal("no creation time")
	}
}

func TestGateLogonNeedsTheBatchRight(t *testing.T) {
	if wintest.RunAsSystem(t) {
		return
	}
	gate := wintest.NewAccount(t, "tg")
	wintest.SetRights(t, gate.SID, true, wintest.DenyLogon...)
	if token, err := gateToken(gate.SID); err == nil {
		_ = token.Close()
		t.Fatal("the logon was granted without the batch right")
	}
	wintest.SetRights(t, gate.SID, true, wintest.BatchLogon)
	token, err := gateToken(gate.SID)
	must(t, err)
	_ = token.Close()
	wintest.SetRights(t, gate.SID, true, "SeDenyBatchLogonRight")
	if token, err := gateToken(gate.SID); err == nil {
		_ = token.Close()
		t.Fatal("the logon was granted to an account that holds the batch right and the batch deny")
	}
	wintest.SetRights(t, gate.SID, false, wintest.BatchLogon)
	if token, err := gateToken(gate.SID); err == nil {
		_ = token.Close()
		t.Fatal("the logon was granted to an account denied batch logon")
	}
}

func TestJobIsAttachedWhenTheProcessIsCreated(t *testing.T) {
	if wintest.RunAsSystem(t) {
		return
	}
	gate, person := wintest.NewAccount(t, "tg"), wintest.NewAccount(t, "tp")
	program := sharedProgram(t)
	personToken := person.Logon(t)
	job, err := newKillJob()
	must(t, err)
	defer func() { _ = windows.CloseHandle(job) }()
	node, err := suspended(personToken, person.SID, gate.SID, program, []string{"-test.run=^TestProbe$"}, "", job)
	must(t, err)
	defer func() { _ = windows.CloseHandle(node.Thread) }()
	defer func() { _ = windows.CloseHandle(node.Process) }()
	if !inJob(node.Process, job) {
		t.Fatal("the suspended node is not in its job before any assignment")
	}
	must(t, windows.CloseHandle(job))
	state, err := windows.WaitForSingleObject(node.Process, 10000)
	must(t, err)
	if state != windows.WAIT_OBJECT_0 {
		t.Fatal("closing the supervisor's handle did not end the suspended node")
	}
}

func TestGateIsInItsJobWhenItIsCreated(t *testing.T) {
	if wintest.RunAsSystem(t) {
		return
	}
	gate, person := wintest.NewAccount(t, "tg"), wintest.NewAccount(t, "tp")
	wintest.SetRights(t, gate.SID, true, append(wintest.DenyLogon, wintest.BatchLogon)...)
	program := sharedProgram(t)
	token, err := gateToken(gate.SID)
	must(t, err)
	defer token.Close()
	g, thread, err := prepareGate(token, person.SID, gate.SID, program, func(h gateHandles) []string {
		return append([]string{"-test.run=^TestGateChild$"}, h.args()...)
	})
	must(t, err)
	defer func() { _ = windows.CloseHandle(thread) }()
	if !inJob(g.process, g.job) {
		t.Fatal("the suspended gate is not in its job before any assignment")
	}
	must(t, windows.CloseHandle(g.job))
	g.job = 0
	select {
	case <-g.Exited():
	case <-time.After(10 * time.Second):
		t.Fatal("closing the supervisor's handle did not end the suspended gate")
	}
	g.Stop()
}

func inJob(process, job windows.Handle) bool {
	var result int32
	ok, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("IsProcessInJob").Call(uintptr(process), uintptr(job), uintptr(unsafe.Pointer(&result)))
	return ok != 0 && result != 0
}

func TestTheSupervisorsProbeHoldsForTheNodeAndBreaksForAWeakenedProcessACL(t *testing.T) {
	if wintest.RunAsSystem(t) {
		return
	}
	gate, person := wintest.NewAccount(t, "tg"), wintest.NewAccount(t, "tp")
	program := sharedProgram(t)
	personToken := person.Logon(t)
	node, err := suspended(personToken, person.SID, gate.SID, program, []string{"-test.run=^TestProbe$"}, "", 0)
	must(t, err)
	defer stopProcess(node)
	if got := ProbeNodeAccess(personToken, node.ProcessId); got != ProtectionHolds {
		t.Fatalf("a healthy node was reported as %q", got)
	}
	system := filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")
	line, err := windows.UTF16FromString(windows.ComposeCommandLine([]string{system, "/c", "ping", "-n", "30", "127.0.0.1"}))
	must(t, err)
	var si windows.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi windows.ProcessInformation
	must(t, windows.CreateProcessAsUser(personToken, windows.StringToUTF16Ptr(system), &line[0], nil, nil, false, windows.DETACHED_PROCESS, nil, nil, &si, &pi))
	defer func() { _ = windows.CloseHandle(pi.Thread) }()
	defer func() { _ = windows.CloseHandle(pi.Process) }()
	defer func() { _ = windows.TerminateProcess(pi.Process, 0) }()
	if got := ProbeNodeAccess(personToken, pi.ProcessId); got != ProtectionBroken {
		t.Fatalf("a process with the person's default ACL was reported as %q", got)
	}
}
