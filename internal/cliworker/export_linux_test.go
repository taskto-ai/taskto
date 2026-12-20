//go:build linux

package cliworker

import (
	"context"
	"os"
	"runtime"
	"strconv"
	"time"

	"golang.org/x/sys/unix"
)

var ParseStatForTest = parseStat

func (w *Worker) KillUIDForTest(uid int) error { return killUID(uid, uidWait, w.killAllAs) }

const TerminalProcessLimitForTest = terminalProcessLimit

func (cfg *Config) EnableTerminalForTest(idle time.Duration) {
	cfg.terminalIdle = idle
}

func (cfg *Config) TerminalFailureForTest(f func()) {
	cfg.terminalFailure = f
}

func init() {
	if len(os.Args) == 3 && os.Args[1] == HelperArg && os.Args[2] == KillAllArg {
		if RunTerminalWorker(context.Background(), os.Args[1:]) != nil {
			os.Exit(2)
		}
		os.Exit(0)
	}
	if len(os.Args) == 5 && os.Args[1] == HelperArg && os.Args[2] == "terminal" {
		runtime.LockOSThread()
		uid, err := strconv.Atoi(os.Args[3])
		if err != nil || runTerminal(uid, os.Args[4], os.Stdin, os.Stdout) != nil {
			os.Exit(2)
		}
		os.Exit(0)
	}
}

var DialTerminalForTest = dialTerminal
var ServeTerminalForTest = (*Worker).serveTerminal

func MasterSizeForTest(t *Terminal) (TerminalSize, error) {
	var size TerminalSize
	err := terminalFD(t.master, func(fd int) error {
		ws, err := unix.IoctlGetWinsize(fd, unix.TIOCGWINSZ)
		if err != nil {
			return err
		}
		size = TerminalSize{Cols: ws.Col, Rows: ws.Row}
		return nil
	})
	return size, err
}
