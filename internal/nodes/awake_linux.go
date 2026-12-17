package nodes

import (
	"syscall"
	"time"
)

const (
	inhibitPath = "/usr/bin/systemd-inhibit"
	sleepPath   = "/usr/bin/sleep"
	inhibitWhy  = "a taskto turn is running"
)

var awakeCommandFor = func() awakeCommand {
	return awakeCommand{
		path: inhibitPath,
		args: []string{"--what=idle:sleep", "--mode=block", "--who=taskto", "--why=" + inhibitWhy, sleepPath, "infinity"},
		attr: &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGTERM},
	}
}

func startAwake(exited func(ran time.Duration)) (func(), error) {
	return startAwakeProcess(awakeCommandFor(), exited)
}
