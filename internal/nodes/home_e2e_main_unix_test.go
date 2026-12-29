//go:build linux || darwin

package nodes

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/nodejobs"
	"taskto.ai/taskto/internal/shellterm"
)

const e2eClientArg = "home-e2e-client"

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == e2eClientArg {
		os.Exit(runE2EClient())
	}
	if len(os.Args) == 2 && os.Args[1] == shellterm.HelperArg {
		os.Exit(shellterm.RunHelper())
	}
	if len(os.Args) == 3 && os.Args[1] == nodejobs.SuperviseArg {
		os.Exit(nodejobs.Supervise(os.Args[2], recordedAwake(os.Args[2]).Hold))
	}
	if len(os.Args) == 6 && os.Args[1] == "node" && os.Args[2] == "login" {
		os.Exit(runTestSignIn(os.Args[3:]))
	}
	clitest.Main()
	localDoctor = func(context.Context) []DoctorLine { return nil }
	os.Exit(m.Run())
}

func runE2EClient() int {
	in := bufio.NewReader(os.Stdin)
	var conn net.Conn
	var br *bufio.Reader
	say := func(format string, args ...any) { fmt.Printf(format+"\n", args...) }
	for {
		line, err := in.ReadString('\n')
		if err != nil {
			return 0
		}
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		switch f[0] {
		case "connect":
			c, err := net.Dial("tcp4", "127.0.0.1:"+f[1])
			if err != nil {
				say("dial-failed")
				continue
			}
			conn, br = c, bufio.NewReader(c)
			if _, err := fmt.Fprintf(c, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", f[2], f[2]); err != nil {
				say("write-failed")
				continue
			}
			status, err := br.ReadString('\n')
			if err != nil {
				say("eof")
				continue
			}
			for {
				head, err := br.ReadString('\n')
				if err != nil || strings.TrimSpace(head) == "" {
					break
				}
			}
			say("%s", strings.TrimSpace(status))
		case "send":
			if _, err := conn.Write([]byte(f[1])); err != nil {
				say("write-failed")
				continue
			}
			say("sent")
		case "recv":
			n, _ := strconv.Atoi(f[1])
			buf := make([]byte, n)
			if _, err := io.ReadFull(br, buf); err != nil {
				say("eof")
				continue
			}
			say("got %s", buf)
		case "shutdown":
			_ = conn.(*net.TCPConn).CloseWrite()
			say("shut")
		case "eof":
			if _, err := br.ReadByte(); err != nil {
				say("eof")
				continue
			}
			say("data")
		}
	}
}

func recordedAwake(dir string) *Awake {
	return newAwakeWith(true, func(func(time.Duration)) (func(), error) {
		_ = os.WriteFile(filepath.Join(dir, "awake-held"), nil, 0o600)
		return func() { _ = os.WriteFile(filepath.Join(dir, "awake-released"), nil, 0o600) }, nil
	}, nil)
}
