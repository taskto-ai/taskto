//go:build unix

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

const holdBeforeChildIsNoted = "trap 'case $BASH_COMMAND in \"child=\\$!\") sleep 2 ;; esac' DEBUG\n"

func TestMacosWithoutSudoPutsTheRulesBackAtOnceWhenItIsSignalledDuringTheCommand(t *testing.T) {
	needTools(t, "bash")
	root, _ := filepath.Abs(filepath.Join("..", ".."))
	script := filepath.Join(root, ".github", "scripts", "macos-without-sudo.sh")
	for _, signal := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP} {
		runSignalledMacosWithoutSudo(t, script, signal, false)
	}
}

func TestMacosWithoutSudoStopsTheCommandWhenTheSignalComesBeforeItsPidIsNoted(t *testing.T) {
	needTools(t, "bash")
	root, _ := filepath.Abs(filepath.Join("..", ".."))
	script := filepath.Join(root, ".github", "scripts", "macos-without-sudo.sh")
	for _, signal := range []syscall.Signal{syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP} {
		runSignalledMacosWithoutSudo(t, script, signal, true)
	}
}

func runSignalledMacosWithoutSudo(t *testing.T, script string, signal syscall.Signal, holdBeforePidIsNoted bool) {
	t.Helper()
	dir := t.TempDir()
	rules := filepath.Join(dir, "sudoers")
	if err := os.WriteFile(rules, []byte(rulesWithout), 0o640); err != nil {
		t.Fatal(err)
	}
	no := filepath.Join(dir, "no")
	visudo := filepath.Join(dir, "visudo")
	for path, body := range map[string]string{no: "#!/bin/sh\nexit 1\n", visudo: "#!/bin/sh\nexit 0\n"} {
		if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	started, pidFile, backup := filepath.Join(dir, "started"), filepath.Join(dir, "pid"), filepath.Join(dir, "backup")
	cmd := exec.Command("bash", script, "tester", "sh", "-c", "echo $$ >\"$1\"; : >\"$2\"; exec sleep 60", "sh", pidFile, started)
	cmd.Env = append(os.Environ(), "SUDOERS_FILE="+rules, "SUDOERS_DIR="+filepath.Join(dir, "none"), "SUDOERS_BACKUP_DIR="+backup, "VISUDO="+visudo, "PERSON_SUDO_PROBE="+no)
	if holdBeforePidIsNoted {
		hold := filepath.Join(dir, "hold.sh")
		if err := os.WriteFile(hold, []byte(holdBeforeChildIsNoted), 0o644); err != nil {
			t.Fatal(err)
		}
		cmd.Env = append(cmd.Env, "BASH_ENV="+hold)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	deadline := time.Now().Add(20 * time.Second)
	for {
		if _, err := os.Stat(started); err == nil {
			break
		}
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			t.Fatalf("%v: the command never started", signal)
		}
		time.Sleep(20 * time.Millisecond)
	}
	during, _ := os.ReadFile(rules)
	if strings.Contains(string(during), "NOPASSWD") {
		t.Fatalf("%v: the rules were not rewritten during the command", signal)
	}
	if err := cmd.Process.Signal(signal); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil {
			t.Errorf("%v: a signalled run passed", signal)
		}
	case <-time.After(15 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatalf("%v: the script waited for the command instead of acting on the signal", signal)
	}
	after, _ := os.ReadFile(rules)
	if string(after) != rulesWithout {
		t.Errorf("%v: the rules were not put back:\n%s", signal, after)
	}
	if _, err := os.Stat(backup); !os.IsNotExist(err) {
		t.Errorf("%v: the backup was left: %v", signal, err)
	}
	leftovers, _ := filepath.Glob(filepath.Join(dir, ".taskto-ci.*"))
	if len(leftovers) != 0 {
		t.Errorf("%v: temporary copies were left: %v", signal, leftovers)
	}
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("%v: the command's pid was not written: %v", signal, err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatalf("%v: the command's pid is not a number: %v", signal, err)
	}
	stopBy := time.Now().Add(5 * time.Second)
	for syscall.Kill(pid, 0) == nil && time.Now().Before(stopBy) {
		time.Sleep(20 * time.Millisecond)
	}
	if syscall.Kill(pid, 0) == nil {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Errorf("%v: the command was left running", signal)
	}
}
