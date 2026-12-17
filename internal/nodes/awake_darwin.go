package nodes

import (
	"os"
	"strconv"
	"syscall"
	"time"
)

const caffeinatePath = "/usr/bin/caffeinate"

var awakeCommandFor = func() awakeCommand {
	return awakeCommand{path: caffeinatePath, args: []string{"-i", "-w", strconv.Itoa(os.Getpid())}, attr: &syscall.SysProcAttr{Setpgid: true}}
}

func startAwake(exited func(ran time.Duration)) (func(), error) {
	return startAwakeProcess(awakeCommandFor(), exited)
}
