package browser

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/privcheck"
	"taskto.ai/taskto/internal/winsec"
	"taskto.ai/taskto/internal/wintest"
)

func TestWindowsChromeGuard(t *testing.T) {
	if os.Getenv("TASKTO_CHROME_TEST") == "" {
		t.Skip("requires installed Chrome")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	token := windows.GetCurrentProcessToken()
	if privcheck.Administrator(token) {
		if os.Getenv("TASKTO_CHROME_TEST") == "child" {
			t.Fatal("child is elevated")
		}
		if _, err := StartWindowsChrome(ctx, "", "", Testing); !errors.Is(err, privcheck.ErrToken) {
			t.Fatal("elevated launch", err)
		}
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(ctx, exe, "-test.v", "-test.run=^TestWindowsChromeGuard$")
		cmd.SysProcAttr = &syscall.SysProcAttr{Token: syscall.Token(wintest.Filtered(t))}
		cmd.Env = []string{"SystemRoot=" + os.Getenv("SystemRoot"), "TEMP=" + os.TempDir(), "TMP=" + os.TempDir(), "TASKTO_CHROME_TEST=child"}
		out, err := cmd.CombinedOutput()
		t.Log(string(out))
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	if err := privcheck.Ordinary(token); err != nil {
		t.Fatal(err)
	}
	sid, err := winsec.UserSID(token)
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	var buf [32768]uint16
	n, err := windows.GetFinalPathNameByHandle(windows.Handle(root.Fd()), &buf[0], uint32(len(buf)), 0)
	if err != nil {
		t.Fatal(err)
	}
	state := strings.TrimPrefix(windows.UTF16ToString(buf[:n]), `\\?\`) + `\Chrome test`
	if err := (winsec.Private{Owner: sid}).EnsureDir(state); err != nil {
		t.Fatal(err)
	}
	b, err := startWindowsChrome(ctx, state, "", Testing)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	var version struct{ Product string }
	if err := b.client.Call(ctx, "", "Browser.getVersion", nil, &version); err != nil || !strings.Contains(version.Product, "Chrome/") {
		t.Fatal(err, version.Product)
	}
	t.Log(version.Product)
	if b.guard.answers.Load() == 0 {
		t.Fatal("proxy challenge not answered")
	}
	if _, err := startWindowsChrome(ctx, state, "", Testing); !errors.Is(err, ErrBrowserInUse) {
		t.Fatal("reused locked profile", err)
	}
	var target struct{ TargetID string }
	if err := b.client.Call(ctx, "", "Target.createTarget", map[string]string{"url": "about:blank"}, &target); err != nil {
		t.Fatal(err)
	}
	session, err := b.guard.waitSession(ctx, target.TargetID)
	if err != nil {
		t.Fatal(err)
	}
	var hits atomic.Int32
	private := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hits.Add(1) }))
	defer private.Close()
	navigate := func() {
		var nav struct{ ErrorText string }
		if err := b.client.Call(ctx, session, "Page.navigate", map[string]string{"url": private.URL}, &nav); err != nil {
			t.Fatal(err)
		}
		if hits.Load() != 0 {
			t.Fatal("bypassed the filter")
		}
	}
	navigate()
	if err := b.guard.filter.Close(); err != nil {
		t.Fatal(err)
	}
	navigate()
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
}
