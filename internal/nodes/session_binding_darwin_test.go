package nodes

import (
	"errors"
	"os"
	"strings"
	"testing"
)

const (
	testProgram = "/Library/Application Support/taskto/node/libexec/taskto"
	testPlist   = "/Library/Application Support/taskto/node/ai.taskto.node.session.plist"
	testPrinted = "gui/501/ai.taskto.node.session = {\n\tactive count = 1\n\tpath = " + testPlist + "\n\ttype = LaunchAgent\n\tstate = running\n\n\tprogram = " + testProgram + "\n\targuments = {\n\t\t" + testProgram + "\n\t\tnode\n\t\trun\n\t}\n\n\tpid = 4242\n}\n"
)

func TestTheJobOfTheNodeIsReadWhenItHasOneProcessOneStateAndOnePlist(t *testing.T) {
	state, err := parseSessionJob(testPrinted)
	if err != nil || state.pid != 4242 || state.plist != testPlist {
		t.Fatalf("%+v %v", state, err)
	}
}

func TestTheJobOfTheNodeIsRefusedWhenAnythingInItCouldBeForged(t *testing.T) {
	for name, printed := range map[string]string{
		"a pid forged in an argument":   strings.Replace(testPrinted, "\t\tnode\n", "\t\tnode\n\tpid = 1234\n", 1),
		"a path forged in an argument":  strings.Replace(testPrinted, "\t\tnode\n", "\t\tnode\n\tpath = /tmp/x.plist\n", 1),
		"a state forged in an argument": strings.Replace(testPrinted, "\t\tnode\n", "\t\tnode\n\tstate = running\n", 1),
		"not running":                   strings.Replace(testPrinted, "state = running", "state = waiting", 1),
		"no pid":                        strings.Replace(testPrinted, "\tpid = 4242\n", "", 1),
		"no path":                       strings.Replace(testPrinted, "\tpath = "+testPlist+"\n", "", 1),
		"process one":                   strings.Replace(testPrinted, "4242", "1", 1),
	} {
		if _, err := parseSessionJob(printed); !errors.Is(err, errSessionJob) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

type binderWorld struct {
	start     string
	startNext string
	path      string
	argv      []string
	execPath  string
	cdhash    string
	recorded  string
	version   uint32
	versions  []uint32
	protected error
	calls     int
	versionAt int
	onCDHash  func()
}

func (w *binderWorld) binder(t *testing.T) nodeBinder {
	t.Helper()
	probe := binderProbe{
		start: func(int32) (string, error) {
			w.calls++
			if w.calls > 1 && w.startNext != "" {
				return w.startNext, nil
			}
			return w.start, nil
		},
		path:      func(int) (string, error) { return w.path, nil },
		arguments: func(int) (string, []string, error) { return w.execPath, w.argv, nil },
		cdhash: func(int) (string, error) {
			if w.onCDHash != nil {
				w.onCDHash()
			}
			return w.cdhash, nil
		},
		version: func(int) (uint32, error) {
			w.versionAt++
			if w.versionAt > 1 && len(w.versions) > 0 {
				return w.versions[0], nil
			}
			return w.version, nil
		},
		protected: func(int) error { return w.protected },
	}
	probe.path = func(pid int) (string, error) {
		if pid == os.Getpid() {
			return testProgram, nil
		}
		return w.path, nil
	}
	b, err := newNodeBinder(testProgram, testPlist, probe)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func goodWorld() *binderWorld {
	return &binderWorld{start: "100.000001", path: testProgram, argv: []string{testProgram, "node", "run"}, execPath: testProgram, cdhash: strings.Repeat("ab", 20), recorded: strings.Repeat("ab", 20), version: 7}
}

func TestTheNodeProcessIsBoundToTheInstalledProgramAndItsPlist(t *testing.T) {
	w := goodWorld()
	b := w.binder(t)
	id, err := b.bind(nodeJobState{pid: 4242, plist: testPlist}, w.recorded)
	if err != nil || id != (nodeIdentity{PID: 4242, Start: "100.000001", Version: 7}) {
		t.Fatalf("%+v %v", id, err)
	}
}

func TestAProcessThatDiffersInAnyWayFromTheInstalledProgramIsRefusedWithItsReason(t *testing.T) {
	for _, tc := range []struct {
		reason string
		change func(w *binderWorld, b *nodeBinder, job *nodeJobState)
	}{
		{"plist path", func(_ *binderWorld, _ *nodeBinder, job *nodeJobState) { job.plist = "/Users/p/Library/x.plist" }},
		{"executable path", func(w *binderWorld, _ *nodeBinder, _ *nodeJobState) { w.path = "/Users/p/copy/taskto" }},
		{"code directory hash", func(w *binderWorld, _ *nodeBinder, _ *nodeJobState) { w.recorded = strings.Repeat("ef", 20) }},
		{"code directory hash", func(w *binderWorld, _ *nodeBinder, _ *nodeJobState) { w.recorded = "" }},
		{"code directory hash", func(w *binderWorld, _ *nodeBinder, _ *nodeJobState) {
			w.cdhash = strings.Repeat("ef", 20)
			w.recorded = w.cdhash
		}},
		{"process changed", func(w *binderWorld, _ *nodeBinder, _ *nodeJobState) { w.versions = []uint32{8} }},
		{"code directory hash", func(w *binderWorld, _ *nodeBinder, _ *nodeJobState) { w.cdhash = strings.Repeat("cd", 20) }},
		{"arguments", func(w *binderWorld, _ *nodeBinder, _ *nodeJobState) {
			w.argv = []string{testProgram, "node", "supervise"}
		}},
		{"arguments", func(w *binderWorld, _ *nodeBinder, _ *nodeJobState) { w.argv = []string{"taskto", "node", "run"} }},
		{"arguments", func(w *binderWorld, _ *nodeBinder, _ *nodeJobState) { w.execPath = "/Users/p/copy/taskto" }},
		{"pid version", func(w *binderWorld, _ *nodeBinder, _ *nodeJobState) { w.version = 0 }},
		{"process changed", func(w *binderWorld, _ *nodeBinder, _ *nodeJobState) { w.startNext = "100.000002" }},
	} {
		w := goodWorld()
		b := w.binder(t)
		job := nodeJobState{pid: 4242, plist: testPlist}
		if tc.reason == "pid version" {
			b.probe.version = func(int) (uint32, error) { return 0, errors.New("no version") }
		} else {
			tc.change(w, &b, &job)
		}
		if _, err := b.bind(job, w.recorded); !errors.Is(err, errNodeBinding) || !strings.Contains(err.Error(), tc.reason) {
			t.Errorf("%s: %v", tc.reason, err)
		}
	}
}

func TestAProcessThatIsNotProtectedIsRefusedWhateverElseItShows(t *testing.T) {
	w := goodWorld()
	w.protected = ErrNodeNotProtected
	if _, err := w.binder(t).bind(nodeJobState{pid: 4242, plist: testPlist}, w.recorded); !errors.Is(err, errNodeBinding) || !errors.Is(err, ErrNodeNotProtected) {
		t.Fatal(err)
	}
}

func TestASupervisorThatIsNotTheInstalledProgramBuildsNoBinder(t *testing.T) {
	probe := goodWorld().binder(t).probe
	probe.path = func(int) (string, error) { return "/tmp/taskto", nil }
	if _, err := newNodeBinder(testProgram, testPlist, probe); !errors.Is(err, errNodeBinding) {
		t.Fatal(err)
	}
}

func TestTheBinderRefusesWhenTheProcessCannotBeRead(t *testing.T) {
	w := goodWorld()
	b := w.binder(t)
	b.probe.start = func(int32) (string, error) { return "", errors.New("gone") }
	if _, err := b.bind(nodeJobState{pid: 4242, plist: testPlist}, w.recorded); !errors.Is(err, errNodeBinding) {
		t.Fatal(err)
	}
}
