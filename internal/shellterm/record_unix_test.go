//go:build linux || darwin

package shellterm

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func recordsIn(t *testing.T, dir string) []record {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join(dir, "*"+recordSuffix))
	if err != nil {
		t.Fatal(err)
	}
	var all []record
	for _, path := range paths {
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var r record
		if err := json.Unmarshal(raw, &r); err != nil {
			t.Fatal(err)
		}
		all = append(all, r)
	}
	return all
}

func writeRecord(t *testing.T, dir string, r record) string {
	t.Helper()
	if err := (Config{Records: dir}).keep(newID(), r); err != nil {
		t.Fatal(err)
	}
	paths, _ := filepath.Glob(filepath.Join(dir, "*"+recordSuffix))
	return paths[0]
}

func TestATerminalIsOnRecordOnlyWhileItRuns(t *testing.T) {
	t.Parallel()
	records := filepath.Join(realDir(t), "records")
	e := newEngine(t, func(c *Config) { c.Records = records })
	term := openHome(t, e)
	kept := recordsIn(t, records)
	if len(kept) != 1 || kept[0].Shell <= 1 || kept[0].ShellStart == "" || kept[0].Helper <= 1 || kept[0].HelperStart == "" {
		t.Fatalf("the records are %+v", kept)
	}
	stale := kept[0]
	stale.ShellStart = "another"
	writeRecord(t, records, stale)
	if live, err := Live(records); live != 1 || err != nil {
		t.Fatalf("%d live terminals of one open and one whose number another program has: %v", live, err)
	}
	term.End(Closed)
	if live, err := Live(records); live != 0 || err != nil {
		t.Fatalf("%d live terminals after the end: %v", live, err)
	}
	if left := recordsIn(t, records); len(left) != 1 || left[0].ShellStart != stale.ShellStart {
		t.Fatalf("an ended terminal left its record: %+v", left)
	}
}

func TestATerminalThatCannotBeRecordedIsNotOpened(t *testing.T) {
	t.Parallel()
	blocked := filepath.Join(realDir(t), "records")
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	e := newEngine(t, func(c *Config) { c.Records = blocked })
	folder, err := OpenHome(e.cfg.Account)
	if err != nil {
		t.Fatal(err)
	}
	defer folder.Close()
	if _, err := e.Open(t.Context(), folder, Command{}, testSize); err == nil || e.open != 0 {
		t.Fatalf("opened with no record: %v", err)
	}
}

func startNode(t *testing.T, dir, scope string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(testProgram(), "node", dir)
	cmd.Env = append(os.Environ(), "TASKTO_TEST_SCOPE="+scope)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	return cmd
}

func killNodeAndHelper(t *testing.T, node *exec.Cmd, records string) {
	t.Helper()
	kept := recordsIn(t, records)
	if len(kept) != 1 {
		t.Fatalf("%d records of a running terminal", len(kept))
	}
	if err := node.Process.Signal(syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(kept[0].Helper, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	_ = node.Process.Kill()
	_ = node.Wait()
}

func TestTheStartSweepEndsWhatAKilledNodeAndHelperLeft(t *testing.T) {
	t.Parallel()
	dir := realDir(t)
	records := filepath.Join(dir, "records")
	node := startNode(t, dir, "")
	child := pidIn(t, filepath.Join(dir, "child"))
	killNodeAndHelper(t, node, records)
	if !alive(child) {
		t.Fatal("nothing was left to sweep: this test proves nothing")
	}
	if err := Sweep(records); err != nil {
		t.Fatal(err)
	}
	if alive(child) {
		t.Fatal("a program of the killed node's terminal is still running")
	}
	if left, _ := os.ReadDir(records); len(left) != 0 {
		t.Fatalf("the sweep left %d records", len(left))
	}
}

func bystander(t *testing.T) (pid int, start string) {
	t.Helper()
	cmd := exec.Command(testProgram(), "sleeper", filepath.Join(realDir(t), "pid"))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	return cmd.Process.Pid, startOf(cmd.Process.Pid)
}

func TestTheStartSweepNeverEndsAProcessThatOnlyHasTheNumber(t *testing.T) {
	t.Parallel()
	pid, start := bystander(t)
	records := filepath.Join(realDir(t), "records")
	writeRecord(t, records, record{Boot: bootID(), Shell: pid, ShellStart: start + "0", Helper: pid, HelperStart: start + "0"})
	if err := Sweep(records); err != nil {
		t.Fatal(err)
	}
	if !alive(pid) {
		t.Fatal("the sweep ended a process it did not start")
	}
	writeRecord(t, records, record{Boot: bootID(), Helper: os.Getpid(), HelperStart: startOf(os.Getpid()) + "0"})
	if err := Sweep(records); err != nil {
		t.Fatal(err)
	}
	if !alive(pid) {
		t.Fatal("the sweep ended the child of a process that only has the helper's number")
	}
	writeRecord(t, records, record{Boot: bootID(), Shell: pid, ShellStart: start})
	if err := Sweep(records); err != nil {
		t.Fatal(err)
	}
	if alive(pid) {
		t.Fatal("the same process with its own start time was left: this test proves nothing")
	}
}

func TestADamagedRecordStopsNothing(t *testing.T) {
	t.Parallel()
	if err := Sweep(filepath.Join(realDir(t), "none")); err != nil {
		t.Fatal(err)
	}
	records := realDir(t)
	for name, text := range map[string]string{
		newID() + recordSuffix: "{", "x" + recordSuffix: `{"shell":1}`, newID() + ".new": "{}",
		"y" + recordSuffix: strings.Repeat("x", recordLimit+1),
	} {
		if err := os.WriteFile(filepath.Join(records, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := Sweep(records); err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(records); len(left) != 0 {
		t.Fatalf("%d damaged records are left", len(left))
	}
}

func TestARecordOfAnotherBootEndsNothing(t *testing.T) {
	t.Parallel()
	pid, start := bystander(t)
	records := filepath.Join(realDir(t), "records")
	if bootID() == "" {
		t.Fatal("this system does not say which start it is in")
	}
	for _, boot := range []string{"another", ""} {
		writeRecord(t, records, record{Boot: boot, Shell: pid, ShellStart: start})
		if err := Sweep(records); err != nil {
			t.Fatal(err)
		}
		if !alive(pid) {
			t.Fatalf("a record of boot %q ended a process", boot)
		}
	}
	if left := recordsIn(t, records); len(left) != 0 {
		t.Fatalf("%d old records are left", len(left))
	}
}

func TestTheRecordsAreNeverFollowedThroughALink(t *testing.T) {
	t.Parallel()
	elsewhere := realDir(t)
	kept := filepath.Join(elsewhere, "mine")
	if err := os.WriteFile(kept, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(realDir(t), "records")
	if err := os.Symlink(elsewhere, link); err != nil {
		t.Fatal(err)
	}
	if err := Sweep(link); err == nil {
		t.Fatal("a link is swept")
	}
	if _, err := os.Lstat(kept); err != nil {
		t.Fatalf("the sweep removed a file behind a link: %v", err)
	}
	if (Config{Records: link}).keep(newID(), record{}) == nil {
		t.Fatal("a record is written behind a link")
	}
}

func TestAnUnknownStartOfTheSystemIsNeverTheSameOne(t *testing.T) {
	t.Parallel()
	if sameBoot("", "") || sameBoot("a", "") || sameBoot("a", "b") || !sameBoot("a", "a") {
		t.Fatal("a record is only good within the start of the system it names")
	}
}
