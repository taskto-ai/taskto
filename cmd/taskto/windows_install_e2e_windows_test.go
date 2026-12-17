package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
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

func doctorOf(t *testing.T, binary string) string {
	t.Helper()
	out, _ := exec.Command(binary, "node", "doctor").CombinedOutput()
	return string(out)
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

func TestWindowsProtectedInstallEndToEnd(t *testing.T) {
	binary := os.Getenv(e2eBinary)
	if binary == "" {
		t.Skip("set " + e2eBinary + " to the built program, in a folder only administrators write, on an elevated Windows runner")
	}
	t.Cleanup(func() {
		inConsole(t, binary, "node", "uninstall")
		_ = exec.Command("net", "user", "taskto-node", "/delete").Run()
	})
	fail := func(step string, r consoleResult) {
		t.Helper()
		t.Fatalf("%s: exit %d, stderr %q\ndoctor:\n%s", step, r.code, r.stderr, doctorOf(t, binary))
	}

	if out, err := exec.Command("net", "user", "taskto-node", "Zx9!notTask1", "/add").CombinedOutput(); err != nil {
		t.Fatalf("making a foreign account: %v %s", err, out)
	}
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
	if out, err := exec.Command("net", "user", "taskto-node", "/delete").CombinedOutput(); err != nil {
		t.Fatalf("removing the foreign account: %v %s", err, out)
	}
	inConsole(t, binary, "node", "uninstall")
	if recordsExist(t) {
		t.Fatal("a refused install left records")
	}

	if r := inConsole(t, binary, "node", "install", "--protected"); r.code != 0 {
		fail("install", r)
	}
	waitRunning(t)
	if !gateAccountExists() || !recordsExist(t) {
		t.Fatal("an install must leave the account and its records")
	}
	t.Log(doctorOf(t, binary))

	if r := inConsole(t, binary, "node", "install", "--protected"); r.code == 0 {
		fail("a second install must be refused", r)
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
	_, service := serviceState(t)
	if service || gateAccountExists() || recordsExist(t) {
		t.Fatalf("uninstall must remove the service (left: %v), the account (left: %v) and the records (left: %v)", service, gateAccountExists(), recordsExist(t))
	}
}
