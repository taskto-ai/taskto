//go:build unix

package clitest

import (
	"os"
	"strings"
	"syscall"
)

const (
	raceVar       = "GORACE"
	raceSleepFlag = "atexit_sleep_ms"
	reexecVar     = "CLITEST_QUICK_EXIT"
)

func quickExit() {
	if !raceEnabled {
		return
	}
	if os.Getenv(reexecVar) != "" {
		_ = os.Unsetenv(reexecVar)
		_ = os.Unsetenv(raceVar)
		return
	}
	if strings.Contains(os.Getenv(raceVar), raceSleepFlag) {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	env := []string{reexecVar + "=1", raceVar + "=" + strings.TrimSpace(os.Getenv(raceVar)+" "+raceSleepFlag+"=0")}
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, raceVar+"=") {
			env = append(env, kv)
		}
	}
	_ = syscall.Exec(exe, os.Args, env)
}
