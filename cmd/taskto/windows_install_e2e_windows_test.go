package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

const e2eBinary = "TASKTO_WINDOWS_INSTALL_E2E_BINARY"

type consoleResult struct {
	code   int
	stderr string
}

func inConsole(t *testing.T, binary string, args ...string) consoleResult {
	t.Helper()
	dir, err := os.MkdirTemp("", "install-e2e")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	errFile := filepath.Join(dir, "stderr.txt")
	line := `cmd.exe /d /s /c ""` + binary + `" ` + strings.Join(args, " ") + ` 2>"` + errFile + `""`
	command, err := windows.UTF16FromString(line)
	if err != nil {
		t.Fatal(err)
	}
	var si windows.StartupInfo
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi windows.ProcessInformation
	if err := windows.CreateProcess(nil, &command[0], nil, nil, false, windows.CREATE_NEW_CONSOLE, nil, nil, &si, &pi); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = windows.CloseHandle(pi.Thread); _ = windows.CloseHandle(pi.Process) }()
	if state, err := windows.WaitForSingleObject(pi.Process, 120_000); err != nil || state != windows.WAIT_OBJECT_0 {
		_ = windows.TerminateProcess(pi.Process, 1)
		t.Fatalf("%q did not finish: %v", args, err)
	}
	var code uint32
	if err := windows.GetExitCodeProcess(pi.Process, &code); err != nil {
		t.Fatal(err)
	}
	text, _ := os.ReadFile(errFile)
	return consoleResult{int(code), strings.TrimSpace(string(text))}
}

func gateAccountExists() bool {
	_, _, _, err := windows.LookupSID("", "taskto-node")
	return err == nil
}

func gateAccountSID() string {
	sid, _, _, err := windows.LookupSID("", "taskto-node")
	if err != nil {
		return ""
	}
	return sid.String()
}

func deleteGateAccountIf(sid string) {
	if sid != "" && gateAccountSID() == sid {
		_ = exec.Command("net", "user", "taskto-node", "/delete").Run()
	}
}

func protectedNodeDirectory(t *testing.T) string {
	t.Helper()
	data, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(data, "taskto", "node")
}

func serviceState(t *testing.T) (svc.State, bool) {
	t.Helper()
	m, err := mgr.Connect()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Disconnect() }()
	s, err := m.OpenService("taskto-node")
	if errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return svc.Stopped, false
	}
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	status, err := s.Query()
	if err != nil {
		t.Fatal(err)
	}
	return status.State, true
}

func recordsExist(t *testing.T) bool {
	t.Helper()
	data, err := windows.KnownFolderPath(windows.FOLDERID_ProgramData, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"install.json", "accounts.json"} {
		if _, err := os.Lstat(filepath.Join(data, "taskto", "node", name)); err == nil {
			return true
		}
	}
	return false
}

func doctorRun(t *testing.T, binary string) (string, int) {
	t.Helper()
	out, err := exec.Command(binary, "node", "doctor").CombinedOutput()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return string(out), 0
	case errors.As(err, &exit):
		return string(out), exit.ExitCode()
	}
	t.Fatal(err)
	return "", 0
}

func doctorOf(t *testing.T, binary string) string {
	t.Helper()
	out, _ := doctorRun(t, binary)
	return out
}

func failedChecks(out string) []string {
	var failed []string
	for _, line := range strings.Split(out, "\n") {
		if name, ok := strings.CutPrefix(strings.TrimSpace(line), "failed "); ok {
			failed = append(failed, name)
		}
	}
	return failed
}

func observeChildren(t *testing.T) (observed func() []uint32, stop func()) {
	t.Helper()
	var mu sync.Mutex
	seen := map[uint32]bool{}
	done := make(chan struct{})
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		for {
			if m, err := mgr.Connect(); err == nil {
				if s, err := m.OpenService("taskto-node"); err == nil {
					if status, err := s.Query(); err == nil && status.ProcessId != 0 {
						snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
						if err == nil {
							entry := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
							for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
								if entry.ParentProcessID == status.ProcessId && strings.EqualFold(windows.UTF16ToString(entry.ExeFile[:]), "taskto.exe") {
									mu.Lock()
									seen[entry.ProcessID] = true
									mu.Unlock()
								}
							}
							_ = windows.CloseHandle(snapshot)
						}
					}
					_ = s.Close()
				}
				_ = m.Disconnect()
			}
			select {
			case <-done:
				return
			case <-time.After(200 * time.Millisecond):
			}
		}
	}()
	observed = func() []uint32 {
		mu.Lock()
		defer mu.Unlock()
		var ids []uint32
		for id := range seen {
			ids = append(ids, id)
		}
		return ids
	}
	return observed, func() { close(done); <-finished }
}

func serviceProcess(t *testing.T) uint32 {
	t.Helper()
	m, err := mgr.Connect()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = m.Disconnect() }()
	s, err := m.OpenService("taskto-node")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	status, err := s.Query()
	if err != nil {
		t.Fatal(err)
	}
	return status.ProcessId
}

func programIDs(t *testing.T, match func(windows.ProcessEntry32) bool) []uint32 {
	t.Helper()
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = windows.CloseHandle(snapshot) }()
	entry := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	var ids []uint32
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		if strings.EqualFold(windows.UTF16ToString(entry.ExeFile[:]), "taskto.exe") && match(entry) {
			ids = append(ids, entry.ProcessID)
		}
	}
	return ids
}

func childPrograms(t *testing.T, parent uint32) []uint32 {
	t.Helper()
	return programIDs(t, func(e windows.ProcessEntry32) bool { return e.ParentProcessID == parent })
}

func logSessions(t *testing.T) {
	t.Helper()
	out, _ := exec.Command("query", "session").CombinedOutput()
	t.Logf("sessions:\n%s", out)
}

func waitRunning(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if state, ok := serviceState(t); ok && state == svc.Running {
			return
		}
		time.Sleep(250 * time.Millisecond)
	}
	t.Fatal("the service is not running")
}

func userModeTraces(t *testing.T) []string {
	t.Helper()
	local, err := windows.KnownFolderPath(windows.FOLDERID_LocalAppData, 0)
	if err != nil {
		t.Fatal(err)
	}
	var found []string
	if _, err := os.Lstat(filepath.Join(local, "taskto")); err == nil {
		found = append(found, "folder")
	} else if !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	key, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Run`, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return found
	}
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = key.Close() }()
	if _, _, err := key.GetStringValue("taskto-node"); err == nil {
		found = append(found, "startup entry")
	} else if !errors.Is(err, registry.ErrNotExist) {
		t.Fatal(err)
	}
	return found
}

func TestWindowsProtectedInstallEndToEnd(t *testing.T) {
	binary := os.Getenv(e2eBinary)
	if binary == "" {
		t.Skip("set " + e2eBinary + " to the built program, in a folder only administrators write, on an elevated Windows runner")
	}
	if gateAccountExists() {
		t.Fatal("an account named taskto-node already exists on this machine; the test will not touch it")
	}
	fail := func(step string, r consoleResult) {
		t.Helper()
		t.Fatalf("%s: exit %d, stderr %q\ndoctor:\n%s", step, r.code, r.stderr, doctorOf(t, binary))
	}

	if found := userModeTraces(t); len(found) != 0 {
		t.Fatalf("a user-mode install is on this machine already: %v", found)
	}
	for _, args := range [][]string{{"node", "install"}, {"node", "install", "--user"}} {
		r := inConsole(t, binary, args...)
		if r.code == 0 || !strings.Contains(r.stderr, "normal terminal") || !strings.Contains(r.stderr, "--protected") {
			t.Fatalf("%q from an elevated console must be refused and say what to do: %+v", args, r)
		}
		_, service := serviceState(t)
		_, err := os.Lstat(protectedNodeDirectory(t))
		if found := userModeTraces(t); service || gateAccountExists() || !errors.Is(err, os.ErrNotExist) || len(found) != 0 {
			t.Fatalf("%q must make nothing: service %v, account %v, records %v, user mode %v", args, service, gateAccountExists(), err, found)
		}
	}

	if out, err := exec.Command("net", "user", "taskto-node", "Zx9!notTask1", "/add").CombinedOutput(); err != nil {
		t.Fatalf("making a foreign account: %v %s", err, out)
	}
	foreign := gateAccountSID()
	if foreign == "" {
		t.Fatal("the foreign account cannot be identified")
	}
	t.Cleanup(func() { deleteGateAccountIf(foreign) })
	if r := inConsole(t, binary, "node", "install", "--protected"); r.code == 0 || !gateAccountExists() {
		t.Fatalf("an account that is not ours must stop the install and stay: %+v", r)
	}
	if _, ok := serviceState(t); ok {
		t.Fatal("a refused install left a service")
	}
	inConsole(t, binary, "node", "uninstall")
	if !gateAccountExists() {
		t.Fatal("uninstall removed an account the install did not make")
	}
	deleteGateAccountIf(foreign)
	if gateAccountExists() {
		t.Fatal("the foreign account was not removed")
	}
	inConsole(t, binary, "node", "uninstall")
	if recordsExist(t) {
		t.Fatal("a refused install left records")
	}

	if r := inConsole(t, binary, "node", "install", "--protected"); r.code != 0 {
		fail("the protected install", r)
	}
	installed := gateAccountSID()
	t.Cleanup(func() {
		inConsole(t, binary, "node", "uninstall")
		deleteGateAccountIf(installed)
	})
	waitRunning(t)
	if installed == "" || !recordsExist(t) {
		t.Fatal("an install must leave the account and its records")
	}
	logSessions(t)
	observed, stopObserving := observeChildren(t)
	defer func() { defer func() { _ = recover() }(); stopObserving() }()
	servicePID := serviceProcess(t)
	deadline := time.Now().Add(60 * time.Second)
	for len(childPrograms(t, servicePID)) == 0 && time.Now().Before(deadline) {
		time.Sleep(time.Second)
	}
	started := childPrograms(t, servicePID)
	t.Logf("the service started %d programs", len(started))
	if os.Getenv("TASKTO_WINDOWS_E2E_EXPECT_PAIR") == "1" && len(started) != 2 {
		t.Fatalf("the service must start the gate and the node, started %d programs", len(started))
	}
	report, code := doctorRun(t, binary)
	t.Log(report)
	failed := failedChecks(report)
	if len(failed) == 0 || failed[0] != "credential" || code == 0 {
		t.Fatalf("an unpaired install fails the credential check, and the exit status says so: exit %d, failed %v", code, failed)
	}
	for _, name := range failed[1:] {
		if name != "gate-process" && name != "node-session" && name != "node-state" {
			t.Fatalf("an unpaired install may fail only the credential and the live probes of the programs the runner cannot start: %v", failed)
		}
	}
	for _, name := range []string{"gate-process", "node-session", "node-state"} {
		if !strings.Contains(report, " "+name+"\n") {
			t.Fatalf("the doctor did not run %s:\n%s", name, report)
		}
	}
	refusals := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotFound) }))
	defer refusals.Close()
	pair := inConsole(t, binary, "node", "pair", "--server", refusals.URL, "--code", "ABCD-EFGH-JKLM-NPQR-STUV-WXYZ-2345-6723", "--name", "e2e")
	if pair.code == 0 || strings.Contains(pair.stderr, "did not answer") || strings.Contains(pair.stderr, "elevated") {
		t.Fatalf("pairing must reach the supervisor and fail with one of its fixed answers: %+v", pair)
	}
	t.Logf("pairing said %q", pair.stderr)
	if !strings.Contains(report, "gate-hidden") {
		t.Fatal("the protected doctor did not run")
	}

	if r := inConsole(t, binary, "node", "install", "--protected"); r.code == 0 {
		fail("a second install must be refused", r)
	}
	for _, args := range [][]string{{"node", "install"}, {"node", "install", "--user"}} {
		if r := inConsole(t, binary, args...); r.code == 0 || !strings.Contains(r.stderr, "has a protected install") {
			fail("a per-user install beside the protected one must be refused and say so", r)
		}
	}
	waitRunning(t)

	for round := range 2 {
		if r := inConsole(t, binary, "node", "update"); r.code != 0 {
			t.Fatalf("update %d: exit %d, stderr %q", round, r.code, r.stderr)
		}
		waitRunning(t)
	}

	if r := inConsole(t, binary, "node", "uninstall"); r.code != 0 {
		fail("uninstall", r)
	}
	stopObserving()
	children := observed()
	t.Logf("the service started %d programs over the whole run (on the runner none can start: its interactive token is a full administrator's, which the node refuses; the LocalSystem tests cover the launch)", len(children))
	for _, id := range children {
		if left := programIDs(t, func(e windows.ProcessEntry32) bool { return e.ProcessID == id }); len(left) != 0 {
			t.Fatalf("uninstall left the program %d running", id)
		}
	}
	_, service := serviceState(t)
	if service || gateAccountExists() || recordsExist(t) {
		t.Fatalf("uninstall must remove the service (left: %v), the account (left: %v) and the records (left: %v)", service, gateAccountExists(), recordsExist(t))
	}
	if _, err := os.Lstat(protectedNodeDirectory(t)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("uninstall must remove the records' directory: %v", err)
	}
	if after := doctorOf(t, binary); strings.Contains(after, "gate-hidden") {
		t.Fatalf("after uninstall the commands must take the user-mode path:\n%s", after)
	}
}
