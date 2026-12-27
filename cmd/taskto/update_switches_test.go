package main

import "testing"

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

func TestAnUpdateTakesAnAgentTurnedOffAsHealthyOnlyWhenItWasOffBefore(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		before, after string
		code          int
	}{
		"off before and after":       {"off", "off", 0},
		"ready before and off after": {"ready", "off", 2},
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
