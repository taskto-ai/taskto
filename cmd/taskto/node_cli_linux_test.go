package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"taskto.ai/taskto/internal/nodes"
)

func cliStateFixture(t *testing.T, settings string) func() (string, error) {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "c")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if settings != "" {
		if err := os.WriteFile(filepath.Join(dir, "cli.json"), []byte(settings), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return func() (string, error) { return dir, nil }
}

func TestNodeRunTakesTheFolderAndTheSwitchOnlyFromThePersonsFlagsAndFile(t *testing.T) {
	for name, tc := range map[string]struct {
		args     []string
		settings string
		workdir  string
		allow    bool
	}{
		"nothing":                    {},
		"the file only":              {settings: `{"workdir":"/home/p/work","allow_unprompted":true}`, workdir: "/home/p/work", allow: true},
		"a flag wins over the file":  {args: []string{"--workdir", "/home/p/flag"}, settings: `{"workdir":"/home/p/work"}`, workdir: "/home/p/flag"},
		"the switch flag alone":      {args: []string{"--allow-unprompted"}, allow: true},
		"the switch flag and a file": {args: []string{"--allow-unprompted"}, settings: `{"allow_unprompted":false}`, allow: true},
		"the file's switch only":     {settings: `{"allow_unprompted":true}`, allow: true},
		"the switch flag off wins":   {args: []string{"--allow-unprompted=false"}, settings: `{"allow_unprompted":true}`},
	} {
		t.Run(name, func(t *testing.T) {
			given, err := parseNodeRun(tc.args)
			if err != nil {
				t.Fatal(err)
			}
			got, err := withNodeCLI(given, cliStateFixture(t, tc.settings))
			if err != nil {
				t.Fatal(err)
			}
			if got.WorkDir != tc.workdir || got.AllowUnprompted != tc.allow || got.CLI == nil {
				t.Errorf("%+v", got)
			}
		})
	}
}

func TestNodeRunRefusesADamagedCLIFileAndAStateItCannotFind(t *testing.T) {
	for name, settings := range map[string]string{
		"an unknown field": `{"server":"x"}`,
		"a relative path":  `{"workdir":"work"}`,
		"not an object":    `[]`,
	} {
		if got, err := withNodeCLI(nodes.NodeOptions{}, cliStateFixture(t, settings)); err == nil || got.CLI != nil {
			t.Errorf("%s: %+v %v", name, got, err)
		}
	}
	failing := func() (string, error) { return "", errors.New("no home") }
	if got, err := withNodeCLI(nodes.NodeOptions{}, failing); err == nil || got.CLI != nil {
		t.Errorf("a node without a state directory: %+v %v", got, err)
	}
}

func TestNodeRunRefusesABadFolderFlag(t *testing.T) {
	for _, bad := range [][]string{
		{"--workdir"},
		{"--workdir="},
		{"--workdir", ""},
		{"--workdir", "work"},
		{"--workdir", "/home/../etc"},
		{"--workdir", "/"},
		{"--workdir", "/home/p/"},
		{"--workdir", "/home/p\x00x"},
		{"--workdir", "/a", "--workdir", "/b"},
		{"--workdir=", "--workdir", "/a"},
		{"--allow-unprompted=maybe"},
		{"--allow-unprompted", "extra"},
	} {
		if _, err := parseNodeRun(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestNodeRunBuildsTheCLIFactoryFromTheStateAndThePersonsSettings(t *testing.T) {
	state := cliStateFixture(t, `{"workdir":"/home/p/work","allow_unprompted":true}`)
	was, wasEntry := nodeStateDir, nodeRunEntry
	t.Cleanup(func() { nodeStateDir, nodeRunEntry = was, wasEntry })
	nodeStateDir = state
	var got nodes.NodeOptions
	nodeRunEntry = func(opts nodes.NodeOptions) error {
		got = opts
		return nil
	}
	if err := runNodeGate([]string{"run"}); err != nil {
		t.Fatal(err)
	}
	if got.CLI == nil || got.WorkDir != "/home/p/work" || !got.AllowUnprompted {
		t.Errorf("%+v", got)
	}
}

func TestNodeRunSuppliesTheSweepThatStopsWhatAnEarlierRunLeft(t *testing.T) {
	state := cliStateFixture(t, "")
	dir, err := state()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("/bin/sh", "-c", "exec sleep 60")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	gone := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(gone)
	}()
	t.Cleanup(func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		<-gone
	})
	stat, err := os.ReadFile("/proc/" + strconv.Itoa(cmd.Process.Pid) + "/stat")
	if err != nil {
		t.Fatal(err)
	}
	fields := strings.Fields(string(stat)[strings.LastIndexByte(string(stat), ')')+1:])
	records := filepath.Join(dir, "cli", ".worker")
	if err := os.MkdirAll(records, 0o700); err != nil {
		t.Fatal(err)
	}
	record := fmt.Sprintf("- %d %s\n", cmd.Process.Pid, fields[19])
	if err := os.WriteFile(filepath.Join(records, "turn-old-1.pid"), []byte(record), 0o600); err != nil {
		t.Fatal(err)
	}

	was, wasEntry := nodeStateDir, nodeRunEntry
	t.Cleanup(func() { nodeStateDir, nodeRunEntry = was, wasEntry })
	nodeStateDir = state
	var got nodes.NodeOptions
	nodeRunEntry = func(opts nodes.NodeOptions) error {
		got = opts
		return nil
	}
	if err := runNodeGate([]string{"run"}); err != nil {
		t.Fatal(err)
	}
	if got.Sweep == nil {
		t.Fatal("the node is started with no sweep of what an earlier run left")
	}
	if err := got.Sweep(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-gone:
	case <-time.After(10 * time.Second):
		t.Fatal("the sweep the node run supplies left the earlier group running")
	}
}
