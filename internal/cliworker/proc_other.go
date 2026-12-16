//go:build !unix && !windows

package cliworker

import (
	"os/exec"
)

type signal int

const (
	sigTerm signal = 15
	sigKill signal = 9
)

func newGroup(*exec.Cmd)            {}
func newSession(*exec.Cmd)          {}
func leadSession(*exec.Cmd)         {}
func signalGroup(int, signal) error { return errUnsupported }
func startTime(int) (string, error) { return "", errUnsupported }

func waitLeader(int) bool { return false }

func groupLive(int) bool { return false }

func groupExists(int) bool { return false }

func bootID() string { return "" }

func execve(string, []string, []string) error { return errUnsupported }
func closeStdin() error                       { return errUnsupported }
func closeFd(int) error                       { return errUnsupported }

func startProcess(cmd *exec.Cmd) error { return cmd.Start() }
