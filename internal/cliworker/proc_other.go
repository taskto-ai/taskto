//go:build !unix

package cliworker

import (
	"io"
	"os"
	"os/exec"
)

const supported = false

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

func socketPair() (*os.File, *os.File, error) { return nil, nil, errUnsupported }

func setUmask(int) {}

func ownedBy(string, int, bool) bool { return false }

func (*Worker) checkLegacyOwners(int) error { return errUnsupported }

func runFilesOp(helperRequest, Layout, *os.File, io.Writer) error { return errUnsupported }
