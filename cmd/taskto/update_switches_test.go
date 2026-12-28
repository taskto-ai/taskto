package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestAnUpdateAcceptsTheCLIWorkersChoiceLeftToServerAdmin(t *testing.T) {
	t.Parallel()
	e := newUpdEnv(t)
	e.release(updNew, "", false, false)
	e.write("fake/config-edit", `.services.taskto.environment.TASKTO_CLI_WORKERS = "" | .services.taskto.environment.TASKTO_CLI_WORKER_SOCKET = "/run/taskto-cli/worker.sock"`)
	e.mutate(updNew, "screenmode")
	if code, _ := e.run(); code != 0 {
		t.Fatalf("exit %d: %v", code, e.status())
	}
	e.wantStatus("updated", "")
}

func TestARunningServerWithNoModeAndNoWorkerSocketBreaksASafetyRule(t *testing.T) {
	t.Parallel()
	e := newUpdEnv(t)
	e.release(updNew, "", false, false)
	e.mutate(updNew, "nosocket")
	if code, _ := e.run(); code != 2 {
		t.Fatalf("exit %d: %v", code, e.status())
	}
	e.wantStatus("stopped", "CLI workers aren't in container mode")
}

func TestAnUpdateTakesAnAgentTurnedOffAsHealthyButNotOneThatDoesNotStart(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		before, after string
		code          int
	}{
		"off before and after":       {"off", "off", 0},
		"ready before and off after": {"ready", "off", 0},
		"ready before, stuck after":  {"ready", "starting", 2},
		"off before, stuck after":    {"off", "starting", 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newUpdEnv(t)
			e.release(updNew, "", false, false)
			e.write("fake/agent-"+updOld, tc.before)
			e.write("fake/agent-"+updNew, tc.after)
			if code, _ := e.run(); code != tc.code {
				t.Fatalf("exit %d, want %d: %v", code, tc.code, e.status())
			}
		})
	}
}

func (e *updEnv) useAnUpdaterFromBeforeTheAgentSwitch() {
	e.t.Helper()
	script := readRepoFile(e.t, "deploy/taskto-update.sh")
	for now, before := range map[string]string{
		`(.agent == "ready" or .agent == "off")`: `.agent == "ready"`,
		` TASKTO_UPDATE_AGENT_OFF=1`:             ``,
	} {
		if strings.Count(script, now) != 1 {
			e.t.Fatalf("the updater has %q %d times", now, strings.Count(script, now))
		}
		script = strings.Replace(script, now, before, 1)
	}
	e.write("old-updater.sh", script)
	e.script = filepath.Join(e.dir, "old-updater.sh")
}

func TestAnOlderUpdaterChangesNothingWhileTheAgentIsOffOrAboutToBe(t *testing.T) {
	t.Parallel()
	for name, file := range map[string]string{"off": "fake/agent-" + updOld, "off after the next start": "fake/agent-off-next-" + updOld} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newUpdEnv(t)
			e.useAnUpdaterFromBeforeTheAgentSwitch()
			e.release(updNew, "", false, false)
			e.write(file, "off")
			e.write("fake/agent-"+updNew, "off")
			if code, _ := e.run(); code != 1 {
				t.Fatalf("exit %d: %v", code, e.status())
			}
			e.wantStatus("failed", "install the new updater first")
			if e.count(`^compose (create|start|stop)`) != 0 || e.count("^compose exec") != 0 {
				t.Errorf("something was changed\n%s", strings.Join(e.calls(), "\n"))
			}
		})
	}
	e := newUpdEnv(t)
	e.useAnUpdaterFromBeforeTheAgentSwitch()
	e.release(updNew, "", false, false)
	if code, _ := e.run(); code != 0 {
		t.Fatalf("with the agent on: exit %d: %v", code, e.status())
	}
}

func TestTheStaticCheckFindsTheServerOnAQuotedPortAndRefusesOneItCannotRead(t *testing.T) {
	t.Parallel()
	e := newUpdEnv(t)
	port := e.server.URL[strings.LastIndex(e.server.URL, ":")+1:]
	check := func(port string) string {
		t.Helper()
		e.write("srv/.env", e.read("srv/.env")+"TASKTO_PORT="+port+"\n")
		cmd := exec.Command("bash", filepath.Join("..", "..", "deploy", "safety-check.sh"), "--static", e.srv)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "FAKE_DIR=" + e.fake, "DOCKER=" + filepath.Join(e.dir, "bin/docker"),
			"TASKTO_ROOT=" + e.srv, "TASKTO_UPDATE_STATE=" + e.state}
		out, _ := cmd.CombinedOutput()
		return string(out)
	}
	if out := check("'" + port + "'"); !strings.Contains(out, "OK") {
		t.Fatalf("a server with its agent on: %s", out)
	}
	e.write("fake/agent-"+updOld, "off")
	if out := check("'" + port + "'"); !strings.Contains(out, "agent is turned off") {
		t.Fatalf("a server with its agent off: %s", out)
	}
	if out := check("1"); !strings.Contains(out, "can't read from the server") {
		t.Fatalf("no server there: %s", out)
	}
}

func (e *updEnv) terminalImage() string {
	e.t.Helper()
	raw, err := os.ReadFile(filepath.Join(e.fake, "terminal-worker"))
	if err != nil && !os.IsNotExist(err) {
		e.t.Fatal(err)
	}
	return strings.TrimSpace(string(raw))
}

const newTerminalImage = "sha256:id-ghcr.io/taskto-ai/taskto-terminal:" + updNew

func TestAnUpdateBringsTheTerminalWorkerInWithItsPublishedImage(t *testing.T) {
	t.Parallel()
	for name, before := range map[string]string{"none before": "", "one built on this machine before": "sha256:built-here"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newUpdEnv(t)
			e.write("fake/no-terminal", updOld+"\n")
			e.write("fake/missing-volumes", "taskto_terminal-run\n")
			if before != "" {
				e.write("fake/terminal-worker", before)
			}
			e.release(updNew, "", false, false)
			if code, _ := e.run(); code != 0 {
				t.Fatalf("exit %d: %v", code, e.status())
			}
			e.wantStatus("updated", "")
			if got := e.terminalImage(); got != newTerminalImage {
				t.Errorf("the terminal worker runs %q, want %q", got, newTerminalImage)
			}
		})
	}
}

func TestAnUpdateStartsNoTerminalWorkerFromAnImageThatWasNotChecked(t *testing.T) {
	t.Parallel()
	e := newUpdEnv(t)
	e.release(updNew, "", false, false)
	e.write("fake/terminal-worker-after-create", "sha256:another")
	if code, _ := e.run(); code == 0 {
		t.Fatal("a terminal worker from another image was started")
	}
	if e.terminalImage() == "sha256:another" {
		t.Error("the other image was started")
	}
}

func TestAnUpdatePutBackLeavesNoNewTerminalWorker(t *testing.T) {
	t.Parallel()
	for name, before := range map[string]string{"none before": "", "one built on this machine before": "sha256:built-here"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newUpdEnv(t)
			e.write("fake/no-terminal", updOld+"\n")
			if before != "" {
				e.write("fake/terminal-worker", before)
				e.write("fake/terminal-by-hand", before)
			}
			e.release(updNew, "", false, false)
			e.failCalls(`^compose start .* @` + updNew)
			if code, _ := e.run(); code == 0 {
				t.Fatal("the update succeeded")
			}
			e.wantStatus("rolled-back", "")
			if got := e.terminalImage(); got == newTerminalImage {
				t.Error("the new version's terminal worker is still there")
			}
			if got := e.terminalImage(); got != before {
				t.Errorf("the terminal worker is %q after the way back, want %q", got, before)
			}
			if started := e.count(`^compose start terminal-worker`); started != 0 != (before != "") {
				t.Errorf("the terminal worker was started %d times", started)
			}
			if e.read("fake/running") != updOld+"\n" {
				t.Errorf("running %q", e.read("fake/running"))
			}
		})
	}
}

func TestAnUpdatePutBackStaysPutBackWhenTheHandStartedTerminalWorkerCannotReturn(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ byHand, fail string }{
		"it can't be made":          {"sha256:built-here", `^compose create .* terminal-worker @`},
		"its tag has another image": {"sha256:another", `^never$`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newUpdEnv(t)
			e.write("fake/no-terminal", updOld+"\n")
			e.write("fake/terminal-worker", "sha256:built-here")
			e.write("fake/terminal-by-hand", tc.byHand)
			e.release(updNew, "", false, false)
			e.failCalls(`^compose start .* @`+updNew, tc.fail)
			if code, _ := e.run(); code == 0 {
				t.Fatal("the update succeeded")
			}
			e.wantStatus("rolled-back", "")
			if got := e.terminalImage(); got != "" {
				t.Errorf("a terminal worker from %q is there", got)
			}
			if e.count(`^compose start terminal-worker`) != 0 {
				t.Error("a terminal worker was started")
			}
		})
	}
}

func TestATerminalSocketVolumeThatBindsAHostDirectoryBreaksASafetyRule(t *testing.T) {
	t.Parallel()
	for name, set := range map[string]func(e *updEnv){
		"in the settings": func(e *updEnv) {
			e.write("fake/config-edit", `.volumes["terminal-run"].driver_opts = {type: "none", o: "bind", device: "/srv/private"}`)
		},
		"in Docker": func(e *updEnv) { e.write("fake/volume-options", "taskto_terminal-run /srv/private\n") },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newUpdEnv(t)
			e.release(updNew, "", false, false)
			set(e)
			if code, _ := e.run(); code != 1 {
				t.Fatalf("exit %d: %v", code, e.status())
			}
			e.wantStatus("failed", "the volume of the terminal worker's socket")
			if e.count(`^compose (create|start|stop)`) != 0 {
				t.Error("something was changed")
			}
		})
	}
	t.Run("running", func(t *testing.T) {
		t.Parallel()
		for options, want := range map[string]string{"": "", "taskto_terminal-run /srv/private\n": "the volume of the terminal worker's socket"} {
			e := newUpdEnv(t)
			e.write("fake/volume-options", options)
			cmd := e.command()
			cmd.Args[1] = filepath.Join(filepath.Dir(e.script), "safety-check.sh")
			cmd.Env = append(cmd.Env, "TASKTO_ROOT="+e.srv)
			out, err := cmd.CombinedOutput()
			if (err != nil) != (want != "") || !strings.Contains(string(out), want) {
				t.Errorf("options %q: %v\n%s", options, err, out)
			}
		}
	})
}

func TestATerminalWorkerThatIsLessIsolatedBreaksASafetyRule(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ edit, want string }{
		"a network":       {`del(.services["terminal-worker"].network_mode)`, "the terminal worker has a network"},
		"a writable root": {`.services["terminal-worker"].read_only = false`, "or a writable root"},
		"privileged":      {`.services["terminal-worker"].privileged = true`, "the terminal worker has more privilege"},
		"a capability":    {`.services["terminal-worker"].cap_add += ["SYS_ADMIN"]`, "the terminal worker has more privilege"},
		"the data":        {`.services["terminal-worker"].volumes += [{type: "volume", source: "cli-homes", target: "/homes"}]`, "something mounted besides"},
		"a host path":     {`.services["terminal-worker"].volumes = [{type: "bind", source: "/srv", target: "/run/taskto-terminal"}]`, "something mounted besides"},
		"a secret":        {`.services["terminal-worker"].environment = {API_KEY: "x"}`, "terminal worker's environment"},
		"a secret file":   {`.services["terminal-worker"].secrets = [{source: "x"}]`, "something mounted besides"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newUpdEnv(t)
			e.release(updNew, "", false, false)
			e.write("fake/config-edit", tc.edit)
			if code, _ := e.run(); code != 1 {
				t.Fatalf("exit %d: %v", code, e.status())
			}
			e.wantStatus("failed", tc.want)
			if e.count(`^compose (create|start|stop)`) != 0 {
				t.Error("something was changed")
			}
		})
	}
	for kind, want := range map[string]string{"terminalnet": "the terminal worker has a network", "terminaldata": "something mounted besides"} {
		t.Run("running with "+kind, func(t *testing.T) {
			t.Parallel()
			e := newUpdEnv(t)
			e.release(updNew, "", false, false)
			e.mutate(updNew, kind)
			if code, _ := e.run(); code != 2 {
				t.Fatalf("exit %d: %v", code, e.status())
			}
			e.wantStatus("stopped", want)
		})
	}
}

func TestAnUpdaterThatTakesTheTerminalWorkerForALocalBuildChangesNothing(t *testing.T) {
	t.Parallel()
	e := newUpdEnv(t)
	script := readRepoFile(t, "deploy/taskto-update.sh")
	const says = " TASKTO_UPDATE_TERMINAL_IMAGE=1"
	if strings.Count(script, says) != 1 {
		t.Fatalf("the updater says %q %d times", says, strings.Count(script, says))
	}
	e.write("old-updater.sh", strings.Replace(script, says, "", 1))
	e.script = filepath.Join(e.dir, "old-updater.sh")
	e.release(updNew, "", false, false)
	if code, _ := e.run(); code != 1 {
		t.Fatalf("exit %d: %v", code, e.status())
	}
	e.wantStatus("failed", "install the new updater first")
	if e.count(`^compose (create|start|stop)`) != 0 || e.count("^compose exec") != 0 {
		t.Errorf("something was changed\n%s", strings.Join(e.calls(), "\n"))
	}
}
