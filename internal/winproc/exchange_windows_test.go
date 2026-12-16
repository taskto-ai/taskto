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

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/privcheck"
	"taskto.ai/taskto/internal/winsec"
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
	var real windows.Token
	t.Log("open", windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY|windows.TOKEN_IMPERSONATE|windows.TOKEN_ASSIGN_PRIMARY, &real))
	t.Log("ordinary pseudo", privcheck.Ordinary(windows.GetCurrentProcessToken()), "real", privcheck.Ordinary(real))
	sid, _ := winsec.UserSID(real)
	pr := winsec.Private{Owner: sid}
	t.Log("checkdir", pr.CheckDir(c.Config), pr.CheckDir(c.Dir), pr.CheckDir(c.Temp))
	_, berr := c.build(real)
	t.Log("build", berr)
	for name, id := range map[string]*windows.KNOWNFOLDERID{"profile": windows.FOLDERID_Profile, "local": windows.FOLDERID_LocalAppData, "roaming": windows.FOLDERID_RoamingAppData, "pf": windows.FOLDERID_ProgramFiles, "pfx86": windows.FOLDERID_ProgramFilesX86, "pd": windows.FOLDERID_ProgramData} {
		path, err := real.KnownFolderPath(id, 0)
		t.Logf("folder %s %q %v local=%v", name, path, err, localPath(path))
	}
	wd, werr := windows.GetWindowsDirectory()
	sd, serr := windows.GetSystemDirectory()
	t.Logf("dirs %q %v %q %v %v %v", wd, werr, sd, serr, localPath(wd), localPath(sd))
	t.Logf("paths %v %v %v", localPath(c.Program), localPath(c.Temp), localPath(c.Config))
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
