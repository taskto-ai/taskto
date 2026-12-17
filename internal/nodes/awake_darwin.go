package nodes

import (
	"strconv"
	"time"
)

const caffeinatePath = "/usr/bin/caffeinate"

var awakeCommandFor = func() awakeCommand {
	return awakeCommand{path: caffeinatePath, args: []string{"-i", "-w", strconv.Itoa(ownPID())}, attr: awakeProcessAttr}
}

func startAwake(exited func(ran time.Duration)) (func(), error) {
	return startAwakeProcess(awakeCommandFor(), exited)
}
