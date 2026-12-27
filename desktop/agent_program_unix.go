//go:build !windows

package main

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"syscall"

	"taskto.ai/taskto/internal/ptyio"
)

const agentSuffix = ""

func agentDirs() []string {
	fixed := []string{"/usr/local/bin", "/usr/bin", "/bin"}
	if runtime.GOOS == "darwin" {
		fixed = append([]string{"/opt/homebrew/bin"}, fixed...)
	}
	if home, err := accountHome(); err == nil {
		fixed = append([]string{filepath.Join(home, ".local", "bin")}, fixed...)
	}
	return withSearchPath(fixed)
}

func trustedAgent(path string) bool {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false
	}
	file, err := os.Stat(real)
	if err != nil || !file.Mode().IsRegular() || file.Mode().Perm()&0o111 == 0 || !changedByOwnerOnly(file) {
		return false
	}
	dir, err := os.Stat(filepath.Dir(real))
	return err == nil && changedByOwnerOnly(dir)
}

func changedByOwnerOnly(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && (stat.Uid == 0 || int(stat.Uid) == os.Getuid()) && info.Mode().Perm()&0o022 == 0
}

func onlyScript(string) bool { return false }

func aloneInGroup(cmd *exec.Cmd) { endsWhole(cmd, &syscall.SysProcAttr{Setpgid: true}) }

func endsWhole(cmd *exec.Cmd, attr *syscall.SysProcAttr) {
	cmd.SysProcAttr = attr
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}

func runOnTerminal(ctx context.Context, a agentProgram, args []string) error {
	master, err := ptyio.OpenMaster()
	if err != nil {
		return err
	}
	defer func() { _ = master.Close() }()
	peer, err := ptyio.OpenPeer(master)
	if err != nil {
		return err
	}
	_ = ptyio.Resize(master, ptyio.Size{Cols: 120, Rows: 40})
	cmd := a.command(ctx, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = peer, peer, peer
	endsWhole(cmd, &syscall.SysProcAttr{Setsid: true, Setctty: true})
	err = cmd.Start()
	_ = peer.Close()
	if err != nil {
		return err
	}
	go func() { _, _ = io.Copy(io.Discard, master) }()
	return cmd.Wait()
}
