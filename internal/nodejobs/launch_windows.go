package nodejobs

import (
	"os"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

func DefaultEnv() []string {
	var env []string
	for _, name := range []string{"SystemRoot", "SystemDrive", "windir", "ComSpec", "PATH", "PATHEXT", "TEMP", "TMP", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "USERNAME", "HOMEDRIVE", "HOMEPATH"} {
		if v, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+v)
		}
	}
	return env
}

func launch(exe string, args, env []string) (*exec.Cmd, <-chan struct{}, error) {
	start := func(flags uint32) (*exec.Cmd, <-chan struct{}, error) {
		cmd := exec.Command(exe, args...)
		cmd.Env = env
		cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: flags}
		if err := cmd.Start(); err != nil {
			return nil, nil, err
		}
		exited := make(chan struct{})
		go func() {
			_ = cmd.Wait()
			close(exited)
		}()
		return cmd, exited, nil
	}
	const base = windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP
	cmd, exited, err := start(base | windows.CREATE_BREAKAWAY_FROM_JOB)
	if err != nil {
		return start(base)
	}
	return cmd, exited, nil
}
