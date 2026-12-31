//go:build linux || darwin

package shellterm

import (
	"strings"
	"testing"
	"time"
)

const unreadFor = 1500 * time.Millisecond

func startEcho(t *testing.T) *process {
	t.Helper()
	e := newEngine(t, func(c *Config) { c.Account.Shell = "/bin/echo" })
	folder, err := OpenHome(e.cfg.Account)
	if err != nil {
		t.Fatal(err)
	}
	defer folder.Close()
	p, err := e.start(t.Context(), newID(), folder.dir, Command{}, testSize)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = p.screen.Close()
		p.end()
	})
	return p
}

func TestTheLastOutputIsKeptForALateReader(t *testing.T) {
	t.Parallel()
	p := startEcho(t)
	time.Sleep(unreadFor)
	if err := p.screen.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	buf := make([]byte, 64)
	for {
		n, err := p.screen.Read(buf)
		out.Write(buf[:n])
		if err != nil || n == 0 {
			break
		}
	}
	if out.String() != "\r\n" {
		t.Fatalf("a program that ended before its terminal was read left %q", out.String())
	}
}

func TestEndingATerminalNobodyReadsIsBounded(t *testing.T) {
	t.Parallel()
	p := startEcho(t)
	time.Sleep(unreadFor)
	began := time.Now()
	p.end()
	if took := time.Since(began); took > hangupGrace+killWait {
		t.Fatalf("ending a terminal with unread output took %v", took)
	}
}
