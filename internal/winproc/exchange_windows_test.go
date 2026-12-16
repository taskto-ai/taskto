package winproc

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"

	"taskto.ai/taskto/internal/wintest"
)

func TestWindowsExchangeChild(t *testing.T) {
	if os.Args[len(os.Args)-1] != "exchange-child" {
		return
	}
	msg, err := bufio.NewReader(os.Stdin).ReadString('\n')
	must(t, err)
	fmt.Print(msg)
	if msg == "wait\n" {
		time.Sleep(time.Minute)
	}
}

func TestWindowsExchange(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	if os.Getenv("TASKTO_TEST_EXCHANGE") == "" {
		exe, err := os.Executable()
		must(t, err)
		cmd := exec.CommandContext(ctx, exe, "-test.run=^TestWindowsExchange$")
		cmd.SysProcAttr = &syscall.SysProcAttr{Token: syscall.Token(wintest.Filtered(t))}
		cmd.Env = []string{"SystemRoot=" + os.Getenv("SystemRoot"), "TEMP=" + os.TempDir(), "TMP=" + os.TempDir(), "TASKTO_TEST_EXCHANGE=1"}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v", out, err)
		}
		return
	}
	c, _ := fixture(t)
	c.Args = []string{"-test.run=^TestWindowsExchangeChild$", "--", "exchange-child"}
	for _, msg := range []string{"hello\n", "wait\n"} {
		run, stop := context.WithCancel(ctx)
		err := c.Exchange(run, func(_ context.Context, send io.Writer, receive io.Reader) error {
			if _, err := io.WriteString(send, msg); err != nil {
				return err
			}
			r := bufio.NewReader(receive)
			line, err := r.ReadString('\n')
			if err != nil || line != msg {
				return errors.New("no echo")
			}
			if strings.HasPrefix(msg, "wait") {
				stop()
			}
			_, err = io.Copy(io.Discard, r)
			return err
		})
		stop()
		if msg == "wait\n" {
			if !errors.Is(err, context.Canceled) {
				t.Fatal("did not stop", err)
			}
		} else {
			must(t, err)
		}
	}
}
