package nodes

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

const (
	helperModeEnv = "TASKTO_NODES_PROTECT_HELPER"
	helperPidEnv  = "TASKTO_NODES_PROTECT_PID"
	helperTimeout = 30 * time.Second
)

func init() {
	switch os.Getenv(helperModeEnv) {
	case "protect":
		runProtectHelper()
	case "attach":
		runAttachHelper()
	case "idle":
		fmt.Println("ready")
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	case "deny":
		if err := unix.PtraceDenyAttach(); err != nil {
			fmt.Println("refused:", err)
			os.Exit(0)
		}
		fmt.Println("ready")
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)
	}
}

func runProtectHelper() {
	probe := systemProbe
	probe.sip = func() error { return nil }
	if err := probe.protect(); err != nil {
		fmt.Println("refused:", err)
		os.Exit(0)
	}
	fmt.Println("protected")
	_, _ = io.Copy(io.Discard, os.Stdin)
	os.Exit(0)
}

func runAttachHelper() {
	pid, err := strconv.Atoi(os.Getenv(helperPidEnv))
	if err != nil {
		fmt.Println("refused: bad pid")
		os.Exit(0)
	}
	if err := unix.PtraceAttach(pid); err != nil {
		fmt.Println("refused:", err)
		os.Exit(0)
	}
	fmt.Println("attached")
	_ = unix.PtraceDetach(pid)
	os.Exit(0)
}

func fakeProbe() handoffProbe {
	return handoffProbe{
		sip:     func() error { return nil },
		signing: func(int) (uint32, error) { return csValid | csRuntime, nil },
		traced:  func(int) (bool, error) { return false, nil },
		deny:    func() error { return nil },
		started: func(int) (unix.Timeval, error) { return unix.Timeval{Sec: 1}, nil },
	}
}

func TestCheckSigningFlags(t *testing.T) {
	for name, tc := range map[string]struct {
		flags uint32
		ok    bool
	}{
		"hardened runtime":      {csValid | csRuntime, true},
		"no runtime":            {csValid, false},
		"get-task-allow":        {csValid | csRuntime | csGetTaskAllow, false},
		"invalid signature":     {csRuntime, false},
		"has been debugged":     {csValid | csRuntime | csDebugged, false},
		"nothing":               {0, false},
		"runtime without valid": {csRuntime | csGetTaskAllow, false},
	} {
		if err := checkSigningFlags(tc.flags); (err == nil) != tc.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestCheckSIPReplyIsClosed(t *testing.T) {
	if err := checkSIPReply([]byte(sipEnabledReply)); err != nil {
		t.Fatal(err)
	}
	for _, reply := range []string{
		"",
		"System Integrity Protection status: disabled.\n",
		"System Integrity Protection status: enabled (Custom Configuration).\n",
		"System Integrity Protection status: unknown (Custom Configuration).\n",
		sipEnabledReply + "extra\n",
		"System Integrity Protection status: enabled.",
	} {
		if err := checkSIPReply([]byte(reply)); !errors.Is(err, ErrHandoffPolicy) {
			t.Errorf("%q: %v", reply, err)
		}
	}
}

func TestPolicyRefusesSIPOff(t *testing.T) {
	probe := fakeProbe()
	probe.sip = func() error { return checkSIPReply([]byte("System Integrity Protection status: disabled.\n")) }
	if err := probe.checkPolicy(); !errors.Is(err, ErrHandoffPolicy) {
		t.Fatalf("policy: %v", err)
	}
	denied := false
	probe.deny = func() error { denied = true; return nil }
	if err := probe.protect(); !errors.Is(err, ErrHandoffPolicy) {
		t.Fatalf("protect: %v", err)
	}
	if !denied {
		t.Fatal("attach was not denied first")
	}
}

func TestPolicyRefusesWeakSigning(t *testing.T) {
	probe := fakeProbe()
	probe.signing = func(int) (uint32, error) { return csValid, nil }
	if err := probe.checkPolicy(); !errors.Is(err, ErrHandoffPolicy) {
		t.Fatalf("got %v", err)
	}
	probe.signing = func(int) (uint32, error) { return 0, unix.EPERM }
	if err := probe.checkPolicy(); !errors.Is(err, ErrHandoffPolicy) {
		t.Fatalf("got %v", err)
	}
}

func TestProtectRefusesATraceInProgress(t *testing.T) {
	probe := fakeProbe()
	if err := probe.protect(); err != nil {
		t.Fatal(err)
	}
	probe.traced = func(int) (bool, error) { return true, nil }
	if err := probe.protect(); !errors.Is(err, ErrNodeNotProtected) {
		t.Fatalf("got %v", err)
	}
	probe.traced = func(int) (bool, error) { return false, unix.EPERM }
	if err := probe.protect(); !errors.Is(err, ErrNodeNotProtected) {
		t.Fatalf("got %v", err)
	}
}

func TestProtectRefusesWhenDenyAttachFails(t *testing.T) {
	probe := fakeProbe()
	probe.deny = func() error { return unix.EPERM }
	if err := probe.protect(); !errors.Is(err, ErrNodeNotProtected) {
		t.Fatalf("got %v", err)
	}
}

func TestCheckProcessFromTheOutside(t *testing.T) {
	probe := fakeProbe()
	var asked []int
	probe.signing = func(pid int) (uint32, error) {
		asked = append(asked, pid)
		return csValid | csRuntime, nil
	}
	if err := probe.checkProcess(4242); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 || asked[0] != 4242 {
		t.Fatalf("asked %v", asked)
	}
	probe.signing = func(int) (uint32, error) { return csValid | csRuntime | csGetTaskAllow, nil }
	if err := probe.checkProcess(4242); !errors.Is(err, ErrNodeNotProtected) {
		t.Fatalf("got %v", err)
	}
	probe = fakeProbe()
	probe.traced = func(int) (bool, error) { return true, nil }
	if err := probe.checkProcess(4242); !errors.Is(err, ErrNodeNotProtected) {
		t.Fatalf("got %v", err)
	}
}

func TestCheckProcessFailsClosedWhenThePidIsReused(t *testing.T) {
	probe := fakeProbe()
	calls := 0
	probe.started = func(int) (unix.Timeval, error) {
		calls++
		return unix.Timeval{Sec: int64(calls)}, nil
	}
	if err := probe.checkProcess(7); !errors.Is(err, ErrNodeNotProtected) {
		t.Fatalf("got %v", err)
	}
	probe.started = func(int) (unix.Timeval, error) { return unix.Timeval{}, unix.ESRCH }
	if err := probe.checkProcess(7); !errors.Is(err, ErrNodeNotProtected) {
		t.Fatalf("got %v", err)
	}
	calls = 0
	probe.started = func(int) (unix.Timeval, error) {
		calls++
		if calls == 2 {
			return unix.Timeval{}, unix.ESRCH
		}
		return unix.Timeval{Sec: 1}, nil
	}
	if err := probe.checkProcess(7); !errors.Is(err, ErrNodeNotProtected) {
		t.Fatalf("got %v", err)
	}
}

func TestProcessStartedIsStableForARunningProcess(t *testing.T) {
	a, err := processStarted(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	b, _ := processStarted(os.Getpid())
	if a != b || a == (unix.Timeval{}) {
		t.Fatalf("%v %v", a, b)
	}
}

func TestCodeSigningStatusOfThisProcessAndAnother(t *testing.T) {
	if _, err := codeSigningStatus(os.Getpid()); err != nil {
		t.Fatal(err)
	}
	if _, err := codeSigningStatus(os.Getppid()); err != nil {
		t.Fatal(err)
	}
	traced, err := processTraced(os.Getpid())
	if err != nil || traced {
		t.Fatalf("traced %v, %v", traced, err)
	}
}

func TestSystemIntegrityProtectionReadsThisMac(t *testing.T) {
	if _, err := os.Stat(csrutilPath); err != nil {
		t.Skip("csrutil is not here")
	}
	err := readSystemIntegrityProtection()
	if err != nil && !errors.Is(err, ErrHandoffPolicy) {
		t.Fatalf("got %v", err)
	}
}

func signedCopy(t *testing.T, args ...string) string {
	t.Helper()
	if _, err := exec.LookPath("codesign"); err != nil {
		t.Skip("codesign is not installed")
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "node")
	if err := os.WriteFile(path, data, 0o700); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("codesign", append([]string{"--force", "--sign", "-"}, append(args, path)...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Skipf("codesign: %v: %s", err, out)
	}
	return path
}

func startHelper(t *testing.T, program, mode string, extraEnv ...string) (*exec.Cmd, io.WriteCloser, *bufio.Reader) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), helperTimeout)
	t.Cleanup(cancel)
	cmd := exec.CommandContext(ctx, program)
	cmd.Env = append([]string{helperModeEnv + "=" + mode}, extraEnv...)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	return cmd, stdin, bufio.NewReader(stdout)
}

func helperAnswer(t *testing.T, program, mode string, extraEnv ...string) string {
	t.Helper()
	_, _, out := startHelper(t, program, mode, extraEnv...)
	line, _ := out.ReadString('\n')
	return strings.TrimSpace(line)
}

func entitlementsFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "entitlements.plist")
	body := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict><key>com.apple.security.get-task-allow</key><true/></dict></plist>
`
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestSignedBuildWithTheRuntimeFlagIsProtected(t *testing.T) {
	program := signedCopy(t, "--options", "runtime")
	if got := helperAnswer(t, program, "protect"); got != "protected" {
		t.Fatalf("got %q", got)
	}
}

func TestSignedBuildWithoutTheRuntimeFlagIsRefused(t *testing.T) {
	program := signedCopy(t)
	got := helperAnswer(t, program, "protect")
	if !strings.HasPrefix(got, "refused:") || !strings.Contains(got, "hardened runtime") {
		t.Fatalf("got %q", got)
	}
}

func TestSignedBuildWithGetTaskAllowIsRefused(t *testing.T) {
	program := signedCopy(t, "--options", "runtime", "--entitlements", entitlementsFile(t))
	got := helperAnswer(t, program, "protect")
	if !strings.HasPrefix(got, "refused:") || !strings.Contains(got, "get-task-allow") {
		t.Fatalf("got %q", got)
	}
}

func TestSupervisorSeesTheNodesSigningFromTheOutside(t *testing.T) {
	for name, tc := range map[string]struct {
		args []string
		ok   bool
	}{
		"runtime":        {[]string{"--options", "runtime"}, true},
		"no runtime":     {nil, false},
		"get-task-allow": {[]string{"--options", "runtime", "--entitlements", "ENTITLEMENTS"}, false},
	} {
		args := append([]string(nil), tc.args...)
		for i := range args {
			if args[i] == "ENTITLEMENTS" {
				args[i] = entitlementsFile(t)
			}
		}
		program := signedCopy(t, args...)
		probe := systemProbe
		cmd, _, out := startHelper(t, program, "protect")
		_, _ = out.ReadString('\n')
		err := probe.checkProcess(cmd.Process.Pid)
		if (err == nil) != tc.ok {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func attachResult(t *testing.T, nodeMode string) (string, error) {
	t.Helper()
	program := signedCopy(t)
	node, _, out := startHelper(t, program, nodeMode)
	if line, _ := out.ReadString('\n'); strings.TrimSpace(line) != "ready" {
		t.Fatalf("node: %q", line)
	}
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	attacher, _, answer := startHelper(t, self, "attach", helperPidEnv+"="+strconv.Itoa(node.Process.Pid))
	line, _ := answer.ReadString('\n')
	return strings.TrimSpace(line), attacher.Wait()
}

func TestDenyAttachChangesWhatAnAttachingProcessSees(t *testing.T) {
	plain, plainErr := attachResult(t, "idle")
	denied, deniedErr := attachResult(t, "deny")
	if denied == "attached" {
		t.Fatal("a second process of the same user attached after PT_DENY_ATTACH")
	}
	if plain == denied && (plainErr == nil) == (deniedErr == nil) {
		t.Fatalf("PT_DENY_ATTACH made no difference: %q %v against %q %v", plain, plainErr, denied, deniedErr)
	}
	t.Logf("without: %q %v; with: %q %v", plain, plainErr, denied, deniedErr)
}
