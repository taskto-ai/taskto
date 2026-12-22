//go:build unix

package main

import (
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

func TestSafetyCheckKeepsTheRemovalsLogAVolumeOfTheServersOwn(t *testing.T) {
	t.Parallel()
	t.Run("the volume of compose.yaml is fine", func(t *testing.T) {
		t.Parallel()
		e := newUpdEnv(t)
		e.release(updNew, "", false, false)
		if code, out := e.run(); code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		e.wantStatus("updated", "")
	})
	const mount = `(.services.taskto.volumes[] | select(.target == "/removals-log"))`
	for name, tc := range map[string]struct{ edit, want string }{
		"it is read-only":                         {mount + `.read_only = true`, "/removals-log isn't one writable named volume"},
		"it is the data volume":                   {mount + `.source = "data"`, "apart from the data volume"},
		"it is a host path":                       {mount + ` |= {type: "bind", source: "/srv/removals", target: "/removals-log"}`, "/removals-log isn't one writable named volume"},
		"it isn't mounted":                        {`.services.taskto.volumes |= map(select(.target != "/removals-log"))`, "/removals-log isn't one writable named volume"},
		"something is mounted inside it":          {`.services.taskto.volumes += [{type: "volume", source: "cli-run", target: "/removals-log/x", volume: {}}]`, "/removals-log isn't one writable named volume"},
		"a config is inside it":                   {`.services.taskto.configs = [{source: "c", target: "/removals-log/c"}] | .configs.c = {file: "/srv/taskto/c"}`, "/removals-log isn't one writable named volume"},
		"the server mounts it twice":              {`.services.taskto.volumes += [{type: "volume", source: "removals-log", target: "/again", read_only: true, volume: {}}]`, "more than once"},
		"another service mounts it":               {`.services["cli-worker"].volumes += [{type: "volume", source: "removals-log", target: "/r", read_only: true, volume: {}}]`, "other than the server"},
		"the server's setting points elsewhere":   {`.services.taskto.environment.TASKTO_REMOVALS_LOG_DIR = "/data/removals"`, "isn't at /removals-log"},
		"the server's setting isn't there at all": {`del(.services.taskto.environment.TASKTO_REMOVALS_LOG_DIR)`, "isn't at /removals-log"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newUpdEnv(t)
			e.release(updNew, "", false, false)
			e.write("fake/config-edit", tc.edit)
			if code, out := e.run(); code != 1 {
				t.Fatalf("exit %d, want 1\n%s", code, out)
			}
			st := e.wantStatus("failed", "break a safety rule")
			if !strings.Contains(fmtReason(st), tc.want) {
				t.Errorf("reason = %v, want %q", st["reason"], tc.want)
			}
			e.wantUntouched()
			if e.count(`^compose start`) != 0 {
				t.Error("a candidate that breaks the rule was started")
			}
		})
	}
}

func TestSafetyCheckKeepsTheRunningRemovalsLogAVolumeOfTheServersOwn(t *testing.T) {
	t.Parallel()
	for kind, want := range map[string]string{
		"":                "",
		"removalsro":      "/removals-log isn't one writable named volume",
		"removalsdata":    "apart from the data volume",
		"removalsbind":    "/removals-log isn't one writable named volume",
		"removalsnone":    "/removals-log isn't one writable named volume",
		"removalstwice":   "more than once",
		"another service": "other than the server",
	} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			e := newUpdEnv(t)
			switch kind {
			case "":
			case "another service":
				data, _ := json.Marshal([]map[string]any{{"Type": "volume", "Name": "taskto_removals-log", "Destination": "/r", "RW": false}})
				e.write("fake/caddy-mounts", string(data))
			default:
				e.mutate(updOld, kind)
			}
			cmd := e.command()
			cmd.Args[1] = filepath.Join(filepath.Dir(e.script), "safety-check.sh")
			cmd.Env = append(cmd.Env, "TASKTO_ROOT="+e.srv)
			out, err := cmd.CombinedOutput()
			if want == "" {
				if err != nil || !strings.Contains(string(out), "OK") {
					t.Fatalf("the removals log's own volume: %v\n%s", err, out)
				}
				return
			}
			if err == nil || !strings.Contains(string(out), want) {
				t.Fatalf("unsafe removals log accepted or the wrong reason (want %q): %v\n%s", want, err, out)
			}
		})
	}
}
