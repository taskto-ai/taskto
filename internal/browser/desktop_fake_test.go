//go:build unix

package browser

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"
)

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func holdLock(path string) {
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil || lockExclusive(f) != nil {
		os.Exit(3)
	}
	child := exec.Command("/bin/sleep", "300")
	if child.Start() != nil {
		os.Exit(4)
	}
	fmt.Println(child.Process.Pid)
	_ = child.Wait()
	os.Exit(5)
}

func spawnHelper(dir string) {
	b, err := os.ReadFile(filepath.Join(dir, "helper"))
	if err != nil {
		return
	}
	script := `echo $$ > helper.pid.tmp; mv helper.pid.tmp helper.pid; exec sleep 300`
	if string(b) == "trap" {
		script = `trap "" TERM; ` + script
	}
	pidFile := filepath.Join(dir, "helper.pid")
	helper := exec.Command("/bin/sh", "-c", script)
	helper.Dir = dir
	if helper.Start() != nil {
		return
	}
	for deadline := time.Now().Add(3 * time.Second); !fileExists(pidFile) && time.Now().Before(deadline); {
		time.Sleep(2 * time.Millisecond)
	}
}

func desktopFakeMain() bool {
	switch {
	case os.Getenv("TASKTO_FAKE_HOLD") != "":
		holdLock(os.Getenv("TASKTO_FAKE_HOLD"))
		return true
	case len(os.Args) == 2 && os.Args[1] == "--version":
		fmt.Println("Chromium 1.2.3.4 fake")
		return true
	case slices.Contains(os.Args, "--remote-debugging-pipe"):
		fakeDesktopChrome()
		return true
	}
	return false
}

func fakeDesktopChrome() {
	var open []int
	var files []string
	for fd := 0; fd < 64; fd++ {
		var st syscall.Stat_t
		if syscall.Fstat(fd, &st) == nil {
			open = append(open, fd)
			files = append(files, fmt.Sprintf("%d:%d", st.Dev, st.Ino))
		}
	}
	var profile string
	for _, a := range os.Args {
		if v, ok := strings.CutPrefix(a, "--user-data-dir="); ok {
			profile = v
		}
	}
	dir := filepath.Dir(profile)
	spawnHelper(dir)
	if conn, err := net.Dial("tcp", proxyOf(os.Args)); err == nil {
		_ = conn.Close()
		_ = os.WriteFile(filepath.Join(dir, "proxy-listening-"+filepath.Base(profile)), nil, 0o600)
	}
	launch, _ := json.Marshal(launchReport{Argv: os.Args[1:], Env: os.Environ(), Fds: open, Files: files, Pid: os.Getpid()})
	_ = os.WriteFile(filepath.Join(dir, "launch-"+filepath.Base(profile)+".json"), launch, 0o600)
	methods, _ := os.OpenFile(filepath.Join(dir, "methods.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	proxy := proxyOf(os.Args)
	var pendingNav int64
	in, out := os.NewFile(3, "devtools-in"), os.NewFile(4, "devtools-out")
	br := bufio.NewReader(in)
	for {
		msg, err := readMessage(br)
		if err != nil {
			os.Exit(0)
		}
		var m struct {
			ID     int64           `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
		}
		_ = json.Unmarshal(msg, &m)
		fmt.Fprintf(methods, "%s %s\n", m.Method, m.Params)
		for fileExists(filepath.Join(dir, "hold")) {
			time.Sleep(2 * time.Millisecond)
		}
		if proxy != "" && guardFake(dir, out, &pendingNav, proxy, m.ID, m.Method) {
			continue
		}
		b, _ := json.Marshal(map[string]any{"id": m.ID, "result": map[string]any{}})
		_, _ = out.Write(append(b, 0))
		if m.Method == "Browser.close" {
			os.Exit(0)
		}
	}
}

func proxyOf(args []string) string {
	for _, a := range args {
		if v, ok := strings.CutPrefix(a, "--proxy-server=http://"); ok {
			return v
		}
	}
	return ""
}

func fakeSend(out *os.File, v any) {
	b, _ := json.Marshal(v)
	_, _ = out.Write(append(b, 0))
}

func guardFake(dir string, out *os.File, pendingNav *int64, proxy string, id int64, method string) bool {
	if failing, _ := os.ReadFile(filepath.Join(dir, "guard-fails")); string(failing) == method {
		fakeSend(out, map[string]any{"id": id, "error": map[string]any{"code": -32000, "message": "refused"}})
		return true
	}
	switch method {
	case "Target.createTarget":
		fakeSend(out, map[string]any{"id": id, "result": map[string]any{"targetId": "T1"}})
		fakeSend(out, map[string]any{"method": "Target.attachedToTarget", "params": map[string]any{
			"sessionId": "S1", "waitingForDebugger": false, "targetInfo": map[string]any{"targetId": "T1", "type": "page"},
		}})
		return true
	case "Page.navigate":
		*pendingNav = id
		fakeSend(out, map[string]any{"method": "Fetch.authRequired", "sessionId": "S1", "params": map[string]any{
			"requestId": "R1", "authChallenge": map[string]any{"source": "Proxy", "origin": "http://" + proxy, "scheme": "basic"},
		}})
		return true
	case "Fetch.continueWithAuth":
		fakeSend(out, map[string]any{"id": id, "result": map[string]any{}})
		if *pendingNav != 0 {
			fakeSend(out, map[string]any{"id": *pendingNav, "result": map[string]any{}})
			*pendingNav = 0
		}
		return true
	}
	return false
}

type launchReport struct {
	Argv  []string `json:"argv"`
	Env   []string `json:"env"`
	Fds   []int    `json:"fds"`
	Files []string `json:"files"`
	Pid   int      `json:"pid"`
}
