package browser

import (
	"context"
	"crypto/rand"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/privcheck"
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
		filtered := wintest.Filtered(t)
		cmd.SysProcAttr = &syscall.SysProcAttr{Token: syscall.Token(filtered)}
		root, err := windows.GetWindowsDirectory()
		if err != nil {
			t.Fatal(err)
		}
		profile, err := filtered.GetUserProfileDirectory()
		if err != nil {
			t.Fatal(err)
		}
		cmd.Env = []string{"SystemRoot=" + root, "windir=" + root, "SystemDrive=" + filepath.VolumeName(root), "USERPROFILE=" + profile,
			"TEMP=" + os.TempDir(), "TMP=" + os.TempDir(), "TASKTO_CHROME_TEST=child"}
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
	checkFilteredFolders(t)
	policy, state := profileState(t)
	dir := filepath.Join(state, "browser")
	stale := filepath.Join(dir, "test-"+rand.Text())
	other := filepath.Join(dir, "test-manual")
	for _, folder := range []string{dir, stale, other} {
		if err := policy.EnsureDir(folder); err != nil {
			t.Fatal(err)
		}
	}
	b, err := startWindowsChrome(ctx, state, "", Testing)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("previous testing profile remains", err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatal("unrelated folder removed", err)
	}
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
	inst := newInstance(Testing, b.client)
	if _, err := inst.eval(ctx, session, 0, `document.body.innerHTML = '<input type="password" name="login" value="fixture-text">'; true`); err != nil {
		t.Fatal(err)
	}
	out, err := inst.do(ctx, Action{Op: OpSnapshot, Browser: Testing, Tab: target.TargetID})
	if err != nil || !HasPasswordField(out.Snapshot) || strings.Contains(out.Snapshot, "fixture-text") {
		t.Fatal("synthetic login was not recognized or redacted", err)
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
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if testProfileName.MatchString(entry.Name()) {
			t.Fatal("testing profile remains after browser shutdown")
		}
	}
}

func checkFilteredFolders(t *testing.T) {
	t.Helper()
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY|windows.TOKEN_IMPERSONATE|windows.TOKEN_ASSIGN_PRIMARY, &token); err != nil {
		t.Fatal(err)
	}
	defer token.Close()
	if err := privcheck.Ordinary(token); err != nil {
		t.Fatal(err)
	}
	for name, id := range map[string]*windows.KNOWNFOLDERID{
		"UserProfile": windows.FOLDERID_Profile, "LocalAppData": windows.FOLDERID_LocalAppData,
		"AppData": windows.FOLDERID_RoamingAppData, "ProgramFiles": windows.FOLDERID_ProgramFiles,
		"ProgramFilesX86": windows.FOLDERID_ProgramFilesX86, "ProgramData": windows.FOLDERID_ProgramData,
	} {
		path, err := token.KnownFolderPath(id, 0)
		if err != nil || !filepath.IsAbs(path) || filepath.Clean(path) != path {
			t.Errorf("filtered token cannot resolve %s to a clean absolute path: %v", name, err)
		}
	}
}
