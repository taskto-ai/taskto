//go:build unix

package browser

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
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

func desktopFakeMain() bool {
	switch {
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
	for fd := 0; fd < 64; fd++ {
		var st syscall.Stat_t
		if syscall.Fstat(fd, &st) == nil {
			open = append(open, fd)
		}
	}
	var profile string
	for _, a := range os.Args {
		if v, ok := strings.CutPrefix(a, "--user-data-dir="); ok {
			profile = v
		}
	}
	dir := filepath.Dir(profile)
	launch, _ := json.Marshal(launchReport{Argv: os.Args[1:], Env: os.Environ(), Fds: open, Pid: os.Getpid()})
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
		for m.Method == "Target.getTargets" && fileExists(filepath.Join(dir, "hold")) {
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
	Argv []string `json:"argv"`
	Env  []string `json:"env"`
	Fds  []int    `json:"fds"`
	Pid  int      `json:"pid"`
}
