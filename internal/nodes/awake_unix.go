//go:build linux || darwin

package nodes

import (
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
)

type awakeCommand struct {
	path string
	args []string
	attr *syscall.SysProcAttr
}

func startAwakeProcess(c awakeCommand, exited func(ran time.Duration)) (func(), error) {
	cmd := exec.Command(c.path, c.args...)
	cmd.Env = []string{"PATH=/usr/bin:/bin"}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil
	cmd.SysProcAttr = c.attr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	begun := time.Now()
	var mu sync.Mutex
	stopped := false
	done := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(done)
		mu.Lock()
		deliberate := stopped
		mu.Unlock()
		if !deliberate {
			exited(time.Since(begun))
		}
	}()
	return func() {
		mu.Lock()
		stopped = true
		mu.Unlock()
		select {
		case <-done:
			return
		default:
		}
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			<-done
		}
	}, nil
}

var awakeProcessAttr = &syscall.SysProcAttr{Setpgid: true}

func ownPID() int { return os.Getpid() }
