//go:build linux || darwin

package nodes

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakeTool struct {
	calls []string
	reply func(call string) (string, error)
}

func (f *fakeTool) run(name string, args ...string) (string, error) {
	call := strings.Join(append([]string{name}, args...), " ")
	f.calls = append(f.calls, call)
	if f.reply == nil {
		return "", nil
	}
	return f.reply(call)
}

type serviceKit struct {
	name    string
	tool    *fakeTool
	backend serviceBackend
	healthy func(call string) (string, error)
	start   []string
	stop    []string
	reload  []string
	unit    func(program string) string
}

func systemdKit(t *testing.T, home string, lingering bool) serviceKit {
	t.Helper()
	tool := &fakeTool{}
	linger := filepath.Join(home, "linger")
	if lingering {
		if err := os.WriteFile(linger, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return serviceKit{
		name:    "systemd",
		tool:    tool,
		backend: systemdBackend{tool: tool.run, login: "person", lingerFile: linger, hasSystemd: func() bool { return true }},
		healthy: func(call string) (string, error) {
			switch call {
			case "systemctl --user is-enabled taskto-node":
				return "enabled\n", nil
			case "systemctl --user is-active taskto-node":
				return "active\n", nil
			}
			return "", nil
		},
		start:  []string{"systemctl --user daemon-reload", "systemctl --user enable taskto-node", "systemctl --user restart taskto-node"},
		stop:   []string{"systemctl --user disable --now taskto-node"},
		reload: []string{"systemctl --user daemon-reload"},
		unit:   func(string) string { return systemdUnit },
	}
}

func launchdKit(t *testing.T, home string) serviceKit {
	t.Helper()
	tool := &fakeTool{}
	plist := filepath.Join(home, "Library", "LaunchAgents", "ai.taskto.node.plist")
	return serviceKit{
		name:    "launchd",
		tool:    tool,
		backend: launchdBackend{tool: tool.run, uid: 501, plist: plist, log: filepath.Join(home, "node.log"), version: func() (string, error) { return "15.1", nil }, arch: "arm64"},
		healthy: func(call string) (string, error) {
			switch call {
			case "launchctl print gui/501/ai.taskto.node":
				return "ai.taskto.node = {\n\tstate = running\n}\n", nil
			case "launchctl print-disabled gui/501":
				return "disabled services = {\n\t\"ai.taskto.node\" => enabled\n}\n", nil
			}
			return "", nil
		},
		start: []string{"launchctl print gui/501/ai.taskto.node", "launchctl print-disabled gui/501", "launchctl bootstrap gui/501 " + plist, "launchctl kickstart -k gui/501/ai.taskto.node"},
		stop:  []string{"launchctl print gui/501/ai.taskto.node", "launchctl bootout gui/501/ai.taskto.node"},
		unit: func(program string) string {
			return string(launchdBackend{log: filepath.Join(home, "node.log")}.unit(program))
		},
	}
}

type serviceFixture struct {
	host    userServiceHost
	home    string
	out     *bytes.Buffer
	program string
	state   *NodeState
}

func newServiceFixture(t *testing.T, build func(t *testing.T, home string) serviceKit) (*serviceFixture, serviceKit) {
	t.Helper()
	state, home := newUserHome(t)
	kit := build(t, home)
	source := filepath.Join(t.TempDir(), "taskto")
	if err := os.WriteFile(source, []byte("the program"), 0o755); err != nil {
		t.Fatal(err)
	}
	out := &bytes.Buffer{}
	f := &serviceFixture{home: home, out: out, program: source, state: state}
	f.host = userServiceHost{
		euid:       func() int { return 1000 },
		terminal:   func() bool { return true },
		privileges: func() error { return nil },
		marker:     filepath.Join(home, "no-protected-install"),
		home:       home,
		backend:    kit.backend,
		openState:  OpenNodeState,
		program:    func() (*os.File, error) { return os.Open(f.program) },
		out:        out,
	}
	return f, kit
}

func eachKit(t *testing.T, run func(t *testing.T, f *serviceFixture, kit serviceKit)) {
	t.Helper()
	builders := map[string]func(t *testing.T, home string) serviceKit{
		"systemd": func(t *testing.T, home string) serviceKit { return systemdKit(t, home, true) },
		"launchd": launchdKit,
	}
	for name, build := range builders {
		t.Run(name, func(t *testing.T) {
			f, kit := newServiceFixture(t, build)
			run(t, f, kit)
		})
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func firstMissing(home string, steps []nodeStateStep) string {
	path := home
	for _, step := range steps {
		path = filepath.Join(path, step.name)
		if _, err := os.Lstat(path); err != nil {
			return path
		}
	}
	return path
}

func TestTheUserServiceFileIsTheFixedTemplateWithTheProgramsPath(t *testing.T) {
	eachKit(t, func(t *testing.T, f *serviceFixture, kit serviceKit) {
		if err := installUserOn(f.host, false); err != nil {
			t.Fatal(err)
		}
		dir, err := f.host.openSteps(f.host.backend.unitSteps(), false)
		if err != nil {
			t.Fatal(err)
		}
		defer dir.Close()
		info, err := dir.Lstat(f.host.backend.unitName())
		if err != nil || info.Mode().Perm() != 0o644 || !info.Mode().IsRegular() {
			t.Fatalf("the service file: %v %v", info, err)
		}
		got := readFile(t, filepath.Join(dir.Name(), f.host.backend.unitName()))
		if want := kit.unit(f.host.programPath()); got != want {
			t.Fatalf("the service file is not the template:\n%s\nwant:\n%s", got, want)
		}
	})
}

func TestTheSystemdUnitIsExactlyTheDocumentedTemplate(t *testing.T) {
	const want = "[Unit]\nDescription=taskto paired computer\n\n[Service]\nExecStart=%h/.local/share/taskto/node/bin/taskto node serve\nRestart=always\nRestartSec=5\nUMask=0077\n\n[Install]\nWantedBy=default.target\n"
	if systemdUnit != want {
		t.Fatalf("the unit is:\n%s", systemdUnit)
	}
	for _, forbidden := range []string{"Environment", "EnvironmentFile", "NoNewPrivileges"} {
		if strings.Contains(systemdUnit, forbidden) {
			t.Errorf("the unit has %s", forbidden)
		}
	}
}

func TestTheLaunchAgentIsTheDocumentedTemplateWithNoEnvironment(t *testing.T) {
	got := string(launchdBackend{log: "/Users/p/Library/Application Support/taskto/node/logs/node.log"}.unit("/Users/p/Library/Application Support/taskto/node/bin/taskto"))
	for _, want := range []string{
		"<key>Label</key>\n\t<string>ai.taskto.node</string>",
		"<string>/Users/p/Library/Application Support/taskto/node/bin/taskto</string>\n\t\t<string>node</string>\n\t\t<string>serve</string>",
		"<key>RunAtLoad</key>\n\t<true/>", "<key>KeepAlive</key>\n\t<true/>",
		"<key>ThrottleInterval</key>\n\t<integer>10</integer>", "<key>ProcessType</key>\n\t<string>Interactive</string>",
		"<key>Umask</key>\n\t<integer>63</integer>",
		"<key>StandardOutPath</key>\n\t<string>/Users/p/Library/Application Support/taskto/node/logs/node.log</string>", "<key>StandardErrorPath</key>\n\t<string>/Users/p/Library/Application Support/taskto/node/logs/node.log</string>",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the plist lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "EnvironmentVariables") {
		t.Error("the plist sets environment variables")
	}
}

func TestAProgramPathWithMarkupIsEscapedInTheLaunchAgent(t *testing.T) {
	got := string(launchdBackend{}.unit("/Users/a&b</string>/taskto"))
	if strings.Contains(got, "a&b<") || !strings.Contains(got, "a&amp;b&lt;/string&gt;") {
		t.Fatalf("the path is not escaped:\n%s", got)
	}
}

func TestInstallCopiesTheProgramPrivatelyAndRunsOnlyTheFixedCommands(t *testing.T) {
	eachKit(t, func(t *testing.T, f *serviceFixture, kit serviceKit) {
		kit.tool.reply = func(call string) (string, error) {
			if strings.HasPrefix(call, "launchctl print") {
				return "", errors.New("not loaded")
			}
			return "", nil
		}
		if err := installUserOn(f.host, false); err != nil {
			t.Fatal(err)
		}
		info, err := os.Lstat(f.host.programPath())
		if err != nil || info.Mode().Perm() != 0o700 || !info.Mode().IsRegular() {
			t.Fatalf("the program copy: %v %v", info, err)
		}
		if readFile(t, f.host.programPath()) != "the program" {
			t.Fatal("the copy differs")
		}
		want := append([]string{}, kit.start...)
		if strings.Join(kit.tool.calls, "\n") != strings.Join(want, "\n") {
			t.Fatalf("commands:\n%s\nwant:\n%s", strings.Join(kit.tool.calls, "\n"), strings.Join(want, "\n"))
		}
		if !strings.Contains(f.out.String(), "taskto node pair --server") {
			t.Fatalf("the next step is not said: %q", f.out)
		}
		if _, err := os.Lstat(filepath.Join(f.state.Path, nodeConfigFile)); err != nil {
			t.Fatalf("node.json: %v", err)
		}
	})
}

func TestInstallRunTwiceReplacesTheCopyAndTheServiceAndLeavesTheCredential(t *testing.T) {
	eachKit(t, func(t *testing.T, f *serviceFixture, kit serviceKit) {
		kit.tool.reply = func(call string) (string, error) {
			if strings.HasPrefix(call, "launchctl print gui/501/") {
				return "", errors.New("not loaded")
			}
			return "", nil
		}
		if err := installUserOn(f.host, false); err != nil {
			t.Fatal(err)
		}
		writeUserRecord(t, f.state, userRecord())
		before := readFile(t, filepath.Join(f.state.Path, gateCredentialName))
		if err := os.WriteFile(f.program, []byte("a newer program"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := installUserOn(f.host, false); err != nil {
			t.Fatal(err)
		}
		if readFile(t, f.host.programPath()) != "a newer program" {
			t.Fatal("the copy was not replaced")
		}
		if readFile(t, filepath.Join(f.state.Path, gateCredentialName)) != before {
			t.Fatal("the credential changed")
		}
		entries, err := os.ReadDir(filepath.Dir(f.host.programPath()))
		if err != nil || len(entries) != 1 {
			t.Fatalf("the program directory: %v %v", entries, err)
		}
	})
}

func TestAnInstallThatFailedAtTheLastStepIsFinishedByRunningItAgain(t *testing.T) {
	eachKit(t, func(t *testing.T, f *serviceFixture, kit serviceKit) {
		failing := true
		kit.tool.reply = func(call string) (string, error) {
			if strings.HasPrefix(call, "launchctl print gui/501/") {
				return "", errors.New("not loaded")
			}
			if failing && (strings.Contains(call, "restart") || strings.Contains(call, "bootstrap")) {
				return "", errors.New("the manager refused")
			}
			return "", nil
		}
		err := installUserOn(f.host, false)
		if err == nil || !strings.Contains(err.Error(), "start the service") {
			t.Fatalf("the failed install: %v", err)
		}
		if _, statErr := os.Lstat(f.host.programPath()); statErr != nil {
			t.Fatalf("the copy is gone: %v", statErr)
		}
		failing = false
		if err := installUserOn(f.host, false); err != nil {
			t.Fatal(err)
		}
		if !f.host.unitPresent() {
			t.Fatal("no service file after the second run")
		}
	})
}

func TestInstallWithNoServiceWritesNoServiceAndRunsNoCommand(t *testing.T) {
	eachKit(t, func(t *testing.T, f *serviceFixture, kit serviceKit) {
		if err := installUserOn(f.host, true); err != nil {
			t.Fatal(err)
		}
		if len(kit.tool.calls) != 0 || f.host.unitPresent() {
			t.Fatalf("a service was made: %v", kit.tool.calls)
		}
		if _, err := os.Lstat(f.host.programPath()); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(f.out.String(), "node serve") {
			t.Fatalf("serve is not mentioned: %q", f.out)
		}
	})
}

func TestInstallRefusesRootNoTerminalAProtectedInstallAndAPrivilegedAccount(t *testing.T) {
	eachKit(t, func(t *testing.T, f *serviceFixture, kit serviceKit) {
		cases := map[string]func(h *userServiceHost){
			"root":      func(h *userServiceHost) { h.euid = func() int { return 0 } },
			"terminal":  func(h *userServiceHost) { h.terminal = func() bool { return false } },
			"privilege": func(h *userServiceHost) { h.privileges = func() error { return errors.New("sudo without a password") } },
			"protected": func(h *userServiceHost) {
				if err := os.WriteFile(h.marker, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			},
		}
		for name, change := range cases {
			h := f.host
			change(&h)
			if err := installUserOn(h, false); err == nil {
				t.Errorf("%s: the install went ahead", name)
			}
			_ = os.Remove(f.host.marker)
		}
		if _, err := os.Lstat(f.host.programPath()); err == nil {
			t.Error("a program was copied by a refused install")
		}
		if len(kit.tool.calls) != 0 {
			t.Errorf("commands ran: %v", kit.tool.calls)
		}
	})
}

func TestInstallRefusesAnAncestorOthersCanWrite(t *testing.T) {
	eachKit(t, func(t *testing.T, f *serviceFixture, kit serviceKit) {
		missing := firstMissing(f.home, f.host.backend.programSteps())
		if err := os.Mkdir(missing, 0o777); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(missing, 0o777); err != nil {
			t.Fatal(err)
		}
		if err := installUserOn(f.host, false); err == nil {
			t.Fatal("the install used a directory others can write")
		}
		if _, err := os.Lstat(f.host.programPath()); err == nil {
			t.Fatal("a program was copied")
		}
	})
}

func TestInstallRefusesALinkWhereTheProgramGoes(t *testing.T) {
	eachKit(t, func(t *testing.T, f *serviceFixture, kit serviceKit) {
		outside := t.TempDir()
		if err := os.Symlink(outside, firstMissing(f.home, f.host.backend.programSteps())); err != nil {
			t.Fatal(err)
		}
		if err := installUserOn(f.host, false); err == nil {
			t.Fatal("the install followed a link")
		}
		entries, _ := os.ReadDir(outside)
		if len(entries) != 0 {
			t.Fatalf("something was written through the link: %v", entries)
		}
	})
}

func TestACopyThatDiffersFromTheProgramIsNeverMovedIntoPlace(t *testing.T) {
	_, home := newUserHome(t)
	root, err := os.OpenRoot(home)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	err = replaceFile(root, "taskto", 0o700, strings.NewReader("bytes"), func(temp string, sum []byte) error {
		return verifyProgramCopy(root)(temp, append([]byte{}, 1, 2, 3))
	})
	if !errors.Is(err, errUserCopyChanged) {
		t.Fatalf("the check: %v", err)
	}
	entries, _ := os.ReadDir(home)
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".new-") || entry.Name() == "taskto" {
			t.Fatalf("left behind: %s", entry.Name())
		}
	}
}

func installedFixture(t *testing.T, f *serviceFixture, kit serviceKit) {
	t.Helper()
	kit.tool.reply = func(call string) (string, error) {
		if strings.HasPrefix(call, "launchctl print gui/501/") {
			return "", errors.New("not loaded")
		}
		return "", nil
	}
	if err := installUserOn(f.host, false); err != nil {
		t.Fatal(err)
	}
	writeUserRecord(t, f.state, userRecord())
	if err := os.MkdirAll(filepath.Join(f.state.Path, "browser", "profile"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.state.Path, "browser", "profile", "cookie"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := mustOpen(t, f.state.Path)
	if err := writeGateStatus(dir, GateStatus{Server: "https://taskto.example", Tunnel: TunnelConnected, Written: time.Now()}); err != nil {
		t.Fatal(err)
	}
	kit.tool.calls = nil
}

func TestUninstallStopsAndRemovesTheServiceCredentialAndProgramButNotThePersonsFiles(t *testing.T) {
	eachKit(t, func(t *testing.T, f *serviceFixture, kit serviceKit) {
		installedFixture(t, f, kit)
		kit.tool.reply = kit.healthy
		if err := uninstallUserOn(f.host, false); err != nil {
			t.Fatal(err)
		}
		for _, gone := range []string{f.host.programPath(), filepath.Join(f.state.Path, gateCredentialName), filepath.Join(f.state.Path, gateStatusName)} {
			if _, err := os.Lstat(gone); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("%s is still there: %v", gone, err)
			}
		}
		if f.host.unitPresent() {
			t.Error("the service file is still there")
		}
		for _, kept := range []string{filepath.Join(f.state.Path, "browser", "profile", "cookie"), filepath.Join(f.state.Path, nodeConfigFile)} {
			if _, err := os.Lstat(kept); err != nil {
				t.Errorf("%s was removed without --forget: %v", kept, err)
			}
		}
		if !strings.Contains(strings.Join(kit.tool.calls, "\n"), kit.stop[len(kit.stop)-1]) {
			t.Errorf("the service was not stopped: %v", kit.tool.calls)
		}
		if kit.name == "systemd" && !strings.Contains(strings.Join(kit.tool.calls, "\n"), kit.reload[0]) {
			t.Errorf("systemd was not reloaded: %v", kit.tool.calls)
		}
	})
}

func TestUninstallWithForgetRemovesTheNodesFilesToo(t *testing.T) {
	eachKit(t, func(t *testing.T, f *serviceFixture, kit serviceKit) {
		installedFixture(t, f, kit)
		kit.tool.reply = kit.healthy
		if err := uninstallUserOn(f.host, true); err != nil {
			t.Fatal(err)
		}
		entries, err := os.ReadDir(f.state.Path)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			if !isStateLock(entry.Name()) {
				t.Errorf("left in the state directory: %s", entry.Name())
			}
		}
	})
}

func TestUninstallRunTwiceFinishesWhatAnInterruptedRunLeft(t *testing.T) {
	eachKit(t, func(t *testing.T, f *serviceFixture, kit serviceKit) {
		installedFixture(t, f, kit)
		kit.tool.reply = kit.healthy
		if err := os.Remove(f.host.programPath()); err != nil {
			t.Fatal(err)
		}
		if err := uninstallUserOn(f.host, false); err != nil {
			t.Fatal(err)
		}
		if err := uninstallUserOn(f.host, false); err != nil {
			t.Fatalf("the second run: %v", err)
		}
	})
}

func TestUninstallKeepsTheCredentialWhileANodeRuns(t *testing.T) {
	eachKit(t, func(t *testing.T, f *serviceFixture, kit serviceKit) {
		installedFixture(t, f, kit)
		kit.tool.reply = kit.healthy
		release, err := LockNodeState(f.state)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		if err := uninstallUserOn(f.host, true); err == nil || !strings.Contains(err.Error(), "no node runs") {
			t.Fatalf("the uninstall: %v", err)
		}
		if _, err := os.Lstat(filepath.Join(f.state.Path, gateCredentialName)); err != nil {
			t.Fatalf("the credential was removed under a running node: %v", err)
		}
	})
}

func TestUninstallRefusesRoot(t *testing.T) {
	eachKit(t, func(t *testing.T, f *serviceFixture, kit serviceKit) {
		f.host.euid = func() int { return 0 }
		if err := uninstallUserOn(f.host, true); !errors.Is(err, errUserRoot) {
			t.Fatalf("%v", err)
		}
	})
}

func TestTheSystemdInstallAsksForLingerAndSaysWhatToDoWhenRefused(t *testing.T) {
	f, kit := newServiceFixture(t, func(t *testing.T, home string) serviceKit { return systemdKit(t, home, false) })
	kit.tool.reply = func(call string) (string, error) {
		if call == "loginctl enable-linger" {
			return "", errors.New("interactive authentication required")
		}
		return "", nil
	}
	if err := installUserOn(f.host, false); err != nil {
		t.Fatalf("a refused linger failed the install: %v", err)
	}
	if !strings.Contains(strings.Join(kit.tool.calls, "\n"), "loginctl enable-linger") {
		t.Fatalf("linger was not asked for: %v", kit.tool.calls)
	}
	if !strings.Contains(f.out.String(), "sudo loginctl enable-linger person") {
		t.Fatalf("the optional command is not printed: %q", f.out)
	}
	for _, call := range kit.tool.calls {
		if strings.Contains(call, "sudo") {
			t.Fatalf("sudo was run: %s", call)
		}
	}
}

func TestTheSystemdInstallAsksForNothingWhenLingerIsOn(t *testing.T) {
	f, kit := newServiceFixture(t, func(t *testing.T, home string) serviceKit { return systemdKit(t, home, true) })
	if err := installUserOn(f.host, false); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(kit.tool.calls, "\n"), "loginctl") {
		t.Fatalf("linger was asked for: %v", kit.tool.calls)
	}
}

func TestTheSystemdInstallWithoutSystemdPointsToNoService(t *testing.T) {
	f, kit := newServiceFixture(t, func(t *testing.T, home string) serviceKit {
		k := systemdKit(t, home, true)
		b := k.backend.(systemdBackend)
		b.hasSystemd = func() bool { return false }
		k.backend = b
		return k
	})
	err := installUserOn(f.host, false)
	if !errors.Is(err, errUserNoSystemd) || !strings.Contains(err.Error(), "--no-service") {
		t.Fatalf("%v", err)
	}
	if len(kit.tool.calls) != 0 {
		t.Fatal("commands ran")
	}
}

func TestTheLaunchAgentInstallRefusesAnOldMacOrAnIntelOne(t *testing.T) {
	for name, change := range map[string]func(b *launchdBackend){
		"old":   func(b *launchdBackend) { b.version = func() (string, error) { return "12.7", nil } },
		"intel": func(b *launchdBackend) { b.arch = "amd64" },
		"none":  func(b *launchdBackend) { b.version = func() (string, error) { return "", errors.New("x") } },
	} {
		f, kit := newServiceFixture(t, launchdKit)
		b := kit.backend.(launchdBackend)
		change(&b)
		f.host.backend = b
		if err := installUserOn(f.host, false); !errors.Is(err, errUserOldMacOS) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestTheLaunchAgentIsNotLoadedWhenThePersonSwitchedItOff(t *testing.T) {
	f, kit := newServiceFixture(t, launchdKit)
	kit.tool.reply = func(call string) (string, error) {
		switch call {
		case "launchctl print gui/501/ai.taskto.node":
			return "", errors.New("not loaded")
		case "launchctl print-disabled gui/501":
			return "disabled services = {\n\t\"ai.taskto.node\" => disabled\n}\n", nil
		}
		return "", nil
	}
	if err := installUserOn(f.host, false); err != nil {
		t.Fatal(err)
	}
	for _, call := range kit.tool.calls {
		if strings.Contains(call, "bootstrap") || strings.Contains(call, "kickstart") {
			t.Fatalf("a disabled agent was loaded: %s", call)
		}
	}
	if !strings.Contains(f.out.String(), "switched off") {
		t.Fatalf("the person is not told: %q", f.out)
	}
}

func TestALoadedLaunchAgentIsBootedOutBeforeItIsLoadedAgain(t *testing.T) {
	f, kit := newServiceFixture(t, launchdKit)
	kit.tool.reply = kit.healthy
	if err := installUserOn(f.host, false); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(kit.tool.calls, "\n")
	if strings.Index(joined, "bootout") <= 0 || strings.Index(joined, "bootout") >= strings.Index(joined, "bootstrap") {
		t.Fatalf("order: %v", kit.tool.calls)
	}
}

func TestToolsRunByAbsolutePathWithAnEnvironmentBuiltFromNothing(t *testing.T) {
	env := userToolEnv(1234, func(name string) string {
		return map[string]string{"HOME": "/home/x", "SECRET": "s", "DBUS_SESSION_BUS_ADDRESS": "unix:path=/run/user/1234/bus"}[name]
	})
	want := []string{"PATH=/usr/bin:/bin", "LANG=C", "XDG_RUNTIME_DIR=/run/user/1234", "DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1234/bus"}
	if strings.Join(env, "|") != strings.Join(want, "|") {
		t.Fatalf("%v", env)
	}
	if _, err := runUserTool(env)("definitely-not-a-tool"); err == nil {
		t.Fatal("a tool outside /usr/bin and /bin ran")
	}
	for _, dir := range userToolDirs {
		if !filepath.IsAbs(dir) || (dir != "/usr/bin" && dir != "/bin") {
			t.Fatalf("tool directory %s", dir)
		}
	}
}

func TestTheServiceStatesAreReadByAClosedParser(t *testing.T) {
	b := launchdBackend{uid: 501}
	for output, want := range map[string]serviceFacts{
		"\"ai.taskto.node\" => true":      {disabled: true},
		"\"ai.taskto.node\" => disabled":  {disabled: true},
		"\"ai.taskto.node\" => enabled":   {},
		"\"ai.taskto.nodeX\" => disabled": {},
		"junk":                            {},
	} {
		b.tool = func(_ string, args ...string) (string, error) {
			if args[0] == "print-disabled" {
				return output, nil
			}
			return "", errors.New("not loaded")
		}
		if got := b.inspect(); got != want {
			t.Errorf("%q: %+v", output, got)
		}
	}
	for output, want := range map[string]bool{"state = running": true, "state = waiting": false, "state = running; rm": false} {
		b.tool = func(_ string, args ...string) (string, error) {
			if args[0] == "print" {
				return output, nil
			}
			return "", nil
		}
		if got := b.inspect().active; got != want {
			t.Errorf("%q: %v", output, got)
		}
	}
}

func pathExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func TestAManualInstallOnAHostWithNoUserManagerIsUninstalledWithoutAnyServiceCommand(t *testing.T) {
	eachKit(t, func(t *testing.T, f *serviceFixture, kit serviceKit) {
		if err := installUserOn(f.host, true); err != nil {
			t.Fatal(err)
		}
		writeUserRecord(t, f.state, userRecord())
		kit.tool.reply = func(string) (string, error) { return "", errors.New("no user manager") }
		if err := uninstallUserOn(f.host, false); err != nil {
			t.Fatalf("the uninstall: %v", err)
		}
		if len(kit.tool.calls) != 0 {
			t.Fatalf("commands ran: %v", kit.tool.calls)
		}
		for _, gone := range []string{f.host.programPath(), filepath.Join(f.state.Path, gateCredentialName)} {
			if pathExists(gone) {
				t.Errorf("%s is still there", gone)
			}
		}
	})
}

func TestForgetKeepsAWorkFolderSetInsideTheStateDirectory(t *testing.T) {
	eachKit(t, func(t *testing.T, f *serviceFixture, kit serviceKit) {
		installedFixture(t, f, kit)
		kit.tool.reply = kit.healthy
		work := filepath.Join(f.state.Path, "work", "projects")
		if err := os.MkdirAll(filepath.Join(work, "deep"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(work, "deep", "mine.txt"), []byte("mine"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(f.state.Path, "work", "default.txt"), []byte("node's"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := SaveNodeSettings(f.state.Root, NodeSettings{CLI: NodeCLISettings{WorkDir: work}}); err != nil {
			t.Fatal(err)
		}
		if err := uninstallUserOn(f.host, true); err != nil {
			t.Fatal(err)
		}
		if readFile(t, filepath.Join(work, "deep", "mine.txt")) != "mine" {
			t.Fatal("the chosen folder was changed")
		}
		for _, gone := range []string{filepath.Join(f.state.Path, "work", "default.txt"), filepath.Join(f.state.Path, "browser"), filepath.Join(f.state.Path, nodeConfigFile)} {
			if pathExists(gone) {
				t.Errorf("%s was kept", gone)
			}
		}
	})
}

func TestForgetKeepsEverythingWhenTheWorkFolderIsTheStateDirectoryItself(t *testing.T) {
	eachKit(t, func(t *testing.T, f *serviceFixture, kit serviceKit) {
		installedFixture(t, f, kit)
		kit.tool.reply = kit.healthy
		if err := SaveNodeSettings(f.state.Root, NodeSettings{CLI: NodeCLISettings{WorkDir: f.state.Path}}); err != nil {
			t.Fatal(err)
		}
		if err := uninstallUserOn(f.host, true); err != nil {
			t.Fatal(err)
		}
		if !pathExists(filepath.Join(f.state.Path, "browser", "profile", "cookie")) {
			t.Fatal("files of the chosen folder were removed")
		}
	})
}

func TestAWorkFolderOutsideTheStateDirectoryIsNeverKept(t *testing.T) {
	keep, all := keptWorkDir("/a/state", "/elsewhere/work")
	if keep != nil || all {
		t.Fatalf("%v %v", keep, all)
	}
	keep, all = keptWorkDir("/a/state", "/a/state/work/p")
	if strings.Join(keep, "/") != "work/p" || all {
		t.Fatalf("%v %v", keep, all)
	}
	if keep, all = keptWorkDir("/a/state", "/a/state-other/work"); keep != nil || all {
		t.Fatalf("a sibling with the same prefix: %v %v", keep, all)
	}
}

func TestUninstallNeverTouchesAProtectedInstallsFilesEvenWhenItsServiceIsStopped(t *testing.T) {
	eachKit(t, func(t *testing.T, f *serviceFixture, kit serviceKit) {
		installedFixture(t, f, kit)
		kit.tool.reply = kit.healthy
		if err := os.WriteFile(f.host.marker, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		before := listTree(t, f.state.Path)
		if err := uninstallUserOn(f.host, true); !errors.Is(err, errUserModeProtected) {
			t.Fatalf("the uninstall: %v", err)
		}
		if after := listTree(t, f.state.Path); strings.Join(before, "\n") != strings.Join(after, "\n") {
			t.Fatalf("the state changed:\n%v\n%v", before, after)
		}
		if len(kit.tool.calls) != 0 {
			t.Fatalf("commands ran: %v", kit.tool.calls)
		}
	})
}

func TestForgetKeepsThePairingLockFileItself(t *testing.T) {
	eachKit(t, func(t *testing.T, f *serviceFixture, kit serviceKit) {
		installedFixture(t, f, kit)
		kit.tool.reply = kit.healthy
		first, err := (gateCredentials{mustOpen(t, f.state.Path)}).lock()
		if err != nil {
			t.Fatal(err)
		}
		first()
		lock := filepath.Join(f.state.Path, gatePairLockName)
		before, err := os.Lstat(lock)
		if err != nil {
			t.Fatal(err)
		}
		if err := uninstallUserOn(f.host, true); err != nil {
			t.Fatal(err)
		}
		after, err := os.Lstat(lock)
		if err != nil || !os.SameFile(before, after) {
			t.Fatalf("the pairing lock file was unlinked or replaced: %v", err)
		}
		dir := mustOpen(t, f.state.Path)
		unlock, err := (gateCredentials{dir}).lock()
		if err != nil {
			t.Fatalf("the pairing lock was left held: %v", err)
		}
		unlock()
	})
}

func TestShellQuoteSurvivesASpaceAndAQuote(t *testing.T) {
	if got := shellQuote("/Users/p/Library/Application Support/taskto/node/bin/taskto"); got != "'/Users/p/Library/Application Support/taskto/node/bin/taskto'" {
		t.Fatalf("%s", got)
	}
	if got := shellQuote("/a'b"); got != `'/a'\''b'` {
		t.Fatalf("%s", got)
	}
}

func TestTheNoServiceMessageQuotesAProgramPathWithASpace(t *testing.T) {
	f, _ := newServiceFixture(t, launchdKit)
	f.host.home = f.home
	if err := installUserOn(f.host, true); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.out.String(), "run "+shellQuote(f.host.programPath())+" node serve") {
		t.Fatalf("%q", f.out)
	}
}

func TestTheLaunchAgentLogsToAPrivateFileTheInstallMakes(t *testing.T) {
	f, kit := newServiceFixture(t, launchdKit)
	kit.tool.reply = func(call string) (string, error) {
		if strings.HasPrefix(call, "launchctl print gui/501/") {
			return "", errors.New("not loaded")
		}
		return "", nil
	}
	b := kit.backend.(launchdBackend)
	b.log = filepath.Join(f.state.Path, "logs", nodeLogName)
	f.host.backend = b
	if err := installUserOn(f.host, false); err != nil {
		t.Fatal(err)
	}
	dirInfo, err := os.Lstat(filepath.Join(f.state.Path, "logs"))
	if err != nil || dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("the logs directory: %v %v", dirInfo, err)
	}
	info, err := os.Lstat(b.log)
	if err != nil || info.Mode().Perm() != 0o600 || !info.Mode().IsRegular() {
		t.Fatalf("the log: %v %v", info, err)
	}
	if !strings.Contains(string(b.unit(f.host.programPath())), "<string>"+b.log+"</string>") {
		t.Fatal("the plist does not write the log")
	}
}

func TestTheNodeLogIsCutToItsTailWhenItPassesTheLimit(t *testing.T) {
	state, _ := newUserHome(t)
	if err := state.Root.Mkdir("logs", 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(state.Path, "logs", nodeLogName)
	data := append(bytes.Repeat([]byte("a"), nodeLogLimit), []byte("the end")...)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := capNodeLog(state.Root); err != nil {
		t.Fatal(err)
	}
	got := readFile(t, path)
	if len(got) != nodeLogKeep || !strings.HasSuffix(got, "the end") {
		t.Fatalf("the log is %d bytes", len(got))
	}
	small := []byte("short")
	if err := os.WriteFile(path, small, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := capNodeLog(state.Root); err != nil || readFile(t, path) != "short" {
		t.Fatalf("a small log changed: %v", err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := capNodeLog(state.Root); err != nil {
		t.Fatalf("no log: %v", err)
	}
}
