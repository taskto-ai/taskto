package cliworker

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/winproc"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == HelperArg {
		os.Exit(RunHelper())
	}
	if os.Getenv("TASKTO_FAKE") == "sleep" {
		time.Sleep(time.Minute)
		os.Exit(0)
	}
	if config := os.Getenv("CLAUDE_CONFIG_DIR"); config != "" {
		os.Exit(fakeCLI(config))
	}
	os.Exit(m.Run())
}

func fakeCLI(config string) int {
	if slices.Contains(os.Args, "exit7") {
		return 7
	}
	var names []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		names = append(names, name)
	}
	if err := os.WriteFile(filepath.Join(config, "env.txt"), []byte(strings.Join(names, "\n")), 0o600); err != nil {
		return 3
	}
	if slices.Contains(os.Args, "env") {
		return 0
	}
	grandchild := exec.Command(os.Args[0])
	grandchild.Env = []string{"TASKTO_FAKE=sleep", "SystemRoot=" + os.Getenv("SystemRoot")}
	if err := grandchild.Start(); err != nil {
		return 4
	}
	os.Stdout.WriteString(strconv.Itoa(os.Getpid()) + " " + strconv.Itoa(grandchild.Process.Pid) + "\n")
	time.Sleep(time.Minute)
	return 0
}

type winHelperRun struct {
	cmd    *exec.Cmd
	out    *bufio.Reader
	root   string
	config string
}

func startWinHelper(t *testing.T, args []string, allowRoot bool, token windows.Token) *winHelperRun {
	t.Helper()
	root := ownDir(t)
	layout := Layout{Root: root}
	program := copyExe(t, ownDir(t), "claude.exe")
	path := os.Getenv("SystemRoot") + `\System32`
	req := helperRequest{
		Op: "exec", LayoutRoot: root, Home: firstHome, CLI: Claude, Bin: program, HeldBin: true,
		Args: args, Path: path, AllowRoot: allowRoot,
	}
	header, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], HelperArg)
	cmd.Env = helperEnv(path)
	cmd.Stdin = bytes.NewReader(append(header, '\n'))
	cmd.Stderr = &testWriter{t}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	newGroup(cmd)
	if token != 0 {
		cmd.SysProcAttr.Token = syscall.Token(token)
	}
	if err := startProcess(cmd); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = signalGroup(cmd.Process.Pid, sigKill) })
	return &winHelperRun{cmd: cmd, out: bufio.NewReader(out), root: root, config: layout.Home(firstHome).ConfigOf(Claude, "")}
}

type testWriter struct{ t *testing.T }

func (w *testWriter) Write(p []byte) (int, error) {
	w.t.Log(strings.TrimSpace(string(p)))
	return len(p), nil
}

func (r *winHelperRun) pids(t *testing.T) (cli, grandchild int) {
	t.Helper()
	line, err := r.out.ReadString('\n')
	if err != nil {
		t.Fatalf("reading the fake CLI's pids: %v", err)
	}
	fields := strings.Fields(line)
	if len(fields) != 2 {
		t.Fatalf("line = %q", line)
	}
	cli, _ = strconv.Atoi(fields[0])
	grandchild, _ = strconv.Atoi(fields[1])
	return cli, grandchild
}

func gone(pid int) bool { return winproc.WaitFor(pid, 15*time.Second) }

func TestClosingTheNodesHandleEndsTheHelperTheCLIAndItsChild(t *testing.T) {
	run := startWinHelper(t, []string{"tree"}, true, 0)
	helper := run.cmd.Process.Pid
	cli, grandchild := run.pids(t)
	for _, pid := range []int{helper, cli, grandchild} {
		if !winproc.Running(pid) {
			t.Fatalf("process %d is not running", pid)
		}
	}
	dropJob(helper)
	for name, pid := range map[string]int{"helper": helper, "CLI": cli, "child": grandchild} {
		if !gone(pid) {
			t.Errorf("the %s outlived the node's handle", name)
		}
	}
	_ = run.cmd.Wait()
}

func TestAKillSignalEndsTheWholeTurnAndForgetsItsJob(t *testing.T) {
	run := startWinHelper(t, []string{"tree"}, true, 0)
	helper := run.cmd.Process.Pid
	cli, grandchild := run.pids(t)
	if err := signalGroup(helper, sigKill); err != nil {
		t.Fatal(err)
	}
	for _, pid := range []int{helper, cli, grandchild} {
		if !gone(pid) {
			t.Errorf("process %d is still running", pid)
		}
	}
	jobsMu.Lock()
	_, held := jobs[helper]
	jobsMu.Unlock()
	if held {
		t.Error("the job is still registered")
	}
	_ = run.cmd.Wait()
	if err := signalGroup(1, sigKill); err == nil {
		t.Error("a signal to process 1 was not refused")
	}
}

func TestTheHelperPassesTheCLIsExitCodeThrough(t *testing.T) {
	run := startWinHelper(t, []string{"exit7"}, true, 0)
	err := run.cmd.Wait()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 7 {
		t.Fatalf("wait = %v", err)
	}
}

func TestTheCLIGetsExactlyTheClosedEnvironment(t *testing.T) {
	t.Setenv("TASKTO_TOOLS_TOKEN", "secret")
	t.Setenv("GITHUB_TOKEN", "secret")
	t.Setenv("SERVER_KEY", "secret")
	run := startWinHelper(t, []string{"env"}, true, 0)
	if err := run.cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(run.config, "env.txt"))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, name := range strings.Fields(string(raw)) {
		got[strings.ToUpper(name)] = true
	}
	want := map[string]bool{
		"PATH": true, "TEMP": true, "TMP": true, "CLAUDE_CONFIG_DIR": true, "DISABLE_AUTOUPDATER": true,
		"DISABLE_TELEMETRY": true, "CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC": true,
	}
	for _, name := range winproc.InheritedNames() {
		want[strings.ToUpper(name)] = true
	}
	for name := range got {
		if !want[name] && name != "SYSTEMROOT" {
			t.Errorf("the CLI has the variable %s", name)
		}
	}
	for _, name := range []string{"TASKTO_TOOLS_TOKEN", "GITHUB_TOKEN", "SERVER_KEY"} {
		if got[name] {
			t.Errorf("the CLI has the secret %s", name)
		}
	}
	if !got["CLAUDE_CONFIG_DIR"] || !got["TEMP"] || !got["PATH"] {
		t.Errorf("variables = %v", got)
	}
}

func TestTheEnvironmentBuilderMergesNamesWithoutCase(t *testing.T) {
	dirs := Layout{Root: t.TempDir()}.Home(firstHome)
	vars := env(Claude, "", dirs, `C:\tools`, Overrides{Env: []string{"path=elsewhere", "claude_config_dir=elsewhere", "KEPT=yes"}}, nil, nil, "")
	seen := map[string]int{}
	for _, kv := range vars {
		name, _, _ := strings.Cut(kv, "=")
		seen[strings.ToUpper(name)]++
	}
	for name, n := range seen {
		if n != 1 {
			t.Errorf("%s appears %d times", name, n)
		}
	}
	if !slices.Contains(vars, "KEPT=yes") {
		t.Errorf("vars = %q", vars)
	}
}

func TestTheHelperRefusesAnElevatedTokenAndPassesAFilteredOne(t *testing.T) {
	if !windows.GetCurrentProcessToken().IsElevated() {
		if os.Getenv("GITHUB_ACTIONS") == "true" {
			t.Fatal("the hosted runner is expected to be elevated")
		}
		t.Skip("this account is not elevated")
	}
	refused := startWinHelper(t, []string{"env"}, false, 0)
	err := refused.cmd.Wait()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 2 {
		t.Fatalf("an elevated helper without the override: %v", err)
	}
	if _, err := os.Stat(filepath.Join(refused.config, "env.txt")); err == nil {
		t.Fatal("the CLI ran")
	}
	token, err := winproc.LimitedToken()
	if err != nil {
		t.Fatal(err)
	}
	defer token.Close()
	filtered := startWinHelper(t, []string{"env"}, false, token)
	if err := filtered.cmd.Wait(); err != nil {
		t.Fatalf("a helper with a filtered token: %v", err)
	}
	if _, err := os.Stat(filepath.Join(filtered.config, "env.txt")); err != nil {
		t.Fatalf("the CLI did not run: %v", err)
	}
}
