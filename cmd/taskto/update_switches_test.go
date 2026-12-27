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

func TestAnUpdateLeavesTheTerminalWorkerBuiltOnThisMachineAsItIs(t *testing.T) {
	t.Parallel()
	for name, edit := range map[string]string{"its profile off": "", "its profile on": `.services["terminal-worker"] = {build: {context: "."}}`} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newUpdEnv(t)
			e.release(updNew, "", false, false)
			e.write("fake/terminal-worker", "sha256:built-here")
			if edit != "" {
				e.write("fake/config-edit", edit)
			}
			if code, _ := e.run(); code != 0 {
				t.Fatalf("exit %d: %v", code, e.status())
			}
			e.wantStatus("updated", "")
		})
	}
	e := newUpdEnv(t)
	e.release(updNew, "", false, false)
	e.write("fake/terminal-worker", "sha256:built-here")
	e.write("fake/terminal-worker-after-create", "sha256:another")
	if code, _ := e.run(); code == 0 {
		t.Fatal("a terminal worker from another image was started")
	}
	if _, err := os.Stat(filepath.Join(e.fake, "terminal-worker")); err != nil {
		t.Fatal(err)
	}
}
