package winproc

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/winsec"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func fixture(t *testing.T) (Command, windows.Token) {
	t.Helper()
	var token windows.Token
	must(t, windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY|windows.TOKEN_DUPLICATE|windows.TOKEN_IMPERSONATE|windows.TOKEN_ASSIGN_PRIMARY, &token))
	t.Cleanup(func() { _ = token.Close() })
	sid, err := winsec.UserSID(token)
	must(t, err)
	f, err := os.Open(t.TempDir())
	must(t, err)
	var path [32768]uint16
	n, err := windows.GetFinalPathNameByHandle(windows.Handle(f.Fd()), &path[0], uint32(len(path)), 0)
	must(t, err)
	must(t, f.Close())
	root := strings.TrimPrefix(windows.UTF16ToString(path[:n]), `\\?\`) + `\test folder`
	dir := winsec.Private{Owner: sid}
	must(t, dir.EnsureDir(root))
	exe, err := os.Executable()
	must(t, err)
	b, err := os.ReadFile(exe)
	must(t, err)
	must(t, dir.WriteNew(root, "child.exe", b))
	return Command{
		Environment: Environment{Program: filepath.Join(root, "child.exe"), Temp: root, Config: root, ConfigKey: "CODEX_HOME"},
		Dir:         root, Args: []string{"-test.run=^TestJobChild$", "--", "child", "a \"quoted\" argument\\"},
		Limits: Limits{Processes: 8, Memory: 1 << 30},
	}, token
}

func TestClosedEnvironment(t *testing.T) {
	c, token := fixture(t)
	t.Setenv("TASKTO_TEST_SECRET", "SECRET")
	t.Setenv("codex_HOME", "SECRET")
	t.Setenv("pAtH", "SECRET")
	block, err := c.build(token)
	must(t, err)
	if block[len(block)-1] != 0 || block[len(block)-2] != 0 {
		t.Fatal("missing terminators")
	}
	var keys []string
	for len(block) > 1 {
		n := slices.Index(block, 0)
		s := windows.UTF16ToString(block[:n])
		key, value, _ := strings.Cut(s, "=")
		if value == "" || strings.Contains(value, "SECRET") {
			t.Fatal(key)
		}
		if (key == "TMP" || key == "TEMP" || key == "CODEX_HOME") && value != c.Temp {
			t.Fatal(key)
		}
		keys = append(keys, strings.ToUpper(key))
		block = block[n+1:]
	}
	if got := strings.Join(keys, " "); got != "APPDATA CODEX_HOME COMSPEC HOMEDRIVE HOMEPATH LOCALAPPDATA PATH PATHEXT PROGRAMDATA PROGRAMFILES PROGRAMFILES(X86) SYSTEMDRIVE SYSTEMROOT TEMP TMP USERNAME USERPROFILE WINDIR" {
		t.Fatal(got)
	}
	c.ConfigKey = "Path"
	if _, err := c.build(token); err == nil {
		t.Fatal("allowed PATH")
	}
	c.ConfigKey = "CODEX_HOME"
	c.Program = `C:\good;bad\thing.exe`
	if _, err := c.build(token); err == nil {
		t.Fatal("path injection")
	}
}

func TestJobGrandchild(t *testing.T) {
	if os.Getenv("CODEX_HOME") == "" || os.Args[len(os.Args)-1] != "grandchild" {
		return
	}
	time.Sleep(time.Minute)
}

func TestJobChild(t *testing.T) {
	if len(os.Args) < 3 || os.Args[len(os.Args)-2] != "child" {
		return
	}
	if os.Args[len(os.Args)-1] != "a \"quoted\" argument\\" {
		t.Fatal("quoting")
	}
	exe, err := os.Executable()
	must(t, err)
	spawn := func() *exec.Cmd {
		return exec.CommandContext(t.Context(), exe, "-test.run=^TestJobGrandchild$", "--", "grandchild")
	}
	escape := spawn()
	escape.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_BREAKAWAY_FROM_JOB}
	if err := escape.Start(); !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		if err == nil {
			_ = escape.Process.Kill()
			_ = escape.Wait()
		}
		t.Fatalf("breakaway got %v", err)
	}
	child := spawn()
	must(t, child.Start())
	fmt.Println(child.Process.Pid)
	must(t, child.Wait())
}

func TestJobKillsDescendants(t *testing.T) {
	t.Run("close", func(t *testing.T) { checkJobExit(t, false) })
	t.Run("stop", func(t *testing.T) { checkJobExit(t, true) })
}

func checkJobExit(t *testing.T, stop bool) {
	c, token := fixture(t)
	in, err := os.Open(os.DevNull)
	must(t, err)
	defer in.Close()
	r, w, err := os.Pipe()
	must(t, err)
	defer r.Close()
	defer w.Close()
	c.Stdio = [3]*os.File{in, w, w}
	if token.IsElevated() {
		if tree, err := c.Start(); tree != nil || !errors.Is(err, ErrLaunch) {
			t.Fatal("accepted elevated launch")
		}
	}
	tree, err := c.start(token)
	must(t, err)
	defer tree.Close()
	must(t, w.Close())
	line := make(chan string, 1)
	go func() { s, _ := bufio.NewReader(r).ReadString('\n'); line <- s }()
	var pid uint64
	select {
	case s := <-line:
		pid, err = strconv.ParseUint(strings.TrimSpace(s), 10, 32)
		must(t, err)
	case <-time.After(20 * time.Second):
		t.Fatal("no grandchild")
	}
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	must(t, err)
	defer closeHandle(h)
	if status, err := windows.WaitForSingleObject(h, 0); err != nil || status != uint32(windows.WAIT_TIMEOUT) {
		t.Fatal(status, err)
	}
	if tree.Identity().PID == 0 || tree.Identity().Created == (windows.Filetime{}) {
		t.Fatal("missing process identity")
	}
	if stop {
		if err := WaitEmpty(tree.job, time.Now()); !errors.Is(err, windows.ERROR_TIMEOUT) {
			t.Fatal("running job reported no processes:", err)
		}
		must(t, tree.Stop(0))
	} else {
		must(t, tree.Close())
	}
	if status, err := windows.WaitForSingleObject(h, 10000); err != nil || status != windows.WAIT_OBJECT_0 {
		t.Fatal(status, err)
	}
	select {
	case <-tree.done:
	case <-time.After(10 * time.Second):
		t.Fatal("leader alive")
	}
	_, err = tree.Wait()
	must(t, err)
	must(t, tree.Close())
}

func descend(depth int, f func()) {
	if depth == 0 {
		f()
		return
	}
	descend(depth-1, f)
}

func TestJobAccountingAtEveryStackDepth(t *testing.T) {
	c, token := fixture(t)
	in, err := os.Open(os.DevNull)
	must(t, err)
	defer in.Close()
	out, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	must(t, err)
	defer out.Close()
	c.Stdio = [3]*os.File{in, out, out}
	tree, err := c.start(token)
	must(t, err)
	defer tree.Close()
	for depth := range 6000 {
		got := make(chan error)
		go descend(depth, func() { got <- WaitEmpty(tree.job, time.Now()) })
		if err := <-got; !errors.Is(err, windows.ERROR_TIMEOUT) {
			t.Fatal("running job reported no processes at depth", depth, err)
		}
	}
}

func TestJobLimits(t *testing.T) {
	for _, browser := range []bool{true, false} {
		job, err := newJob(Limits{4, 1 << 30}, browser)
		must(t, err)
		defer closeHandle(job)
		var ui uint32
		must(t, queryJobInformation(job, windows.JobObjectBasicUIRestrictions, unsafe.Pointer(&ui), unsafe.Sizeof(ui)))
		if browser && ui != 0 || !browser && (ui != cliRestrictions || ui&windows.JOB_OBJECT_UILIMIT_READCLIPBOARD != 0) {
			t.Fatal(ui)
		}
		var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
		must(t, queryJobInformation(job, windows.JobObjectExtendedLimitInformation, unsafe.Pointer(&info), unsafe.Sizeof(info)))
		if info.JobMemoryLimit != 1<<30 || info.BasicLimitInformation.ActiveProcessLimit != 4 || info.BasicLimitInformation.LimitFlags&(windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK|windows.JOB_OBJECT_LIMIT_SILENT_BREAKAWAY_OK) != 0 {
			t.Fatal("job limits")
		}
	}
}

func TestLineCLIEnvironment(t *testing.T) {
	c, token := fixture(t)
	c.ConfigKey = "GROK_HOME"
	c.LocalRelayToken = strings.Repeat("a", 64)
	block, err := c.build(token)
	must(t, err)
	var entries []string
	for len(block) > 1 {
		n := slices.Index(block, 0)
		entries = append(entries, windows.UTF16ToString(block[:n]))
		block = block[n+1:]
	}
	for _, want := range []string{"GROK_HOME=" + c.Config, "GROK_DISABLE_AUTOUPDATER=1", "TASKTO_TOOLS_TOKEN=" + c.LocalRelayToken} {
		if !slices.Contains(entries, want) {
			t.Fatal("missing", want)
		}
	}
	c.ConfigKey = "CODEX_HOME"
	if _, err := c.build(token); err != nil {
		t.Fatal(err)
	}
	c.ConfigKey, c.Config = "", ""
	if _, err := c.build(token); err == nil {
		t.Fatal("a relay token without a CLI")
	}
}
