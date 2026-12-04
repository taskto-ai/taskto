//go:build unix

package browser

import (
	"bufio"
	"encoding/json"
	"fmt"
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
	launch, _ := json.Marshal(launchReport{Argv: os.Args[1:], Env: os.Environ(), Fds: open, Files: files, Pid: os.Getpid()})
	_ = os.WriteFile(filepath.Join(dir, "launch-"+filepath.Base(profile)+".json"), launch, 0o600)
	methods, _ := os.OpenFile(filepath.Join(dir, "methods.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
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
		b, _ := json.Marshal(map[string]any{"id": m.ID, "result": map[string]any{}})
		_, _ = out.Write(append(b, 0))
		if m.Method == "Browser.close" {
			os.Exit(0)
		}
	}
}

type launchReport struct {
	Argv  []string `json:"argv"`
	Env   []string `json:"env"`
	Fds   []int    `json:"fds"`
	Files []string `json:"files"`
	Pid   int      `json:"pid"`
}
