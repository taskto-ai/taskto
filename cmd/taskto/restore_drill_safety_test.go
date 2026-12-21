//go:build unix

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func (e *updEnv) drillDir() string {
	e.t.Helper()
	return filepath.Join(e.dir, "drill", "report")
}

func TestRestoreDrillSafetyChecksTheDrillDirectory(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T) (*updEnv, string) {
		e := newUpdEnv(t)
		e.release(updNew, "", false, false)
		dir := e.drillDir()
		for _, d := range []string{dir, filepath.Join(dir, "inner")} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Symlink(dir, filepath.Join(e.dir, "link-drill")); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(e.capacity(), "inner"), 0o755); err != nil {
			t.Fatal(err)
		}
		e.extra = []string{"TASKTO_RESTORE_DRILL_REPORT=" + dir, "TASKTO_CAPACITY_REPORT=" + e.capacity()}
		return e, dir
	}
	replacer := func(e *updEnv, dir string) *strings.Replacer {
		return strings.NewReplacer("DRILL", dir, "{linkdrill}", filepath.Join(e.dir, "link-drill"), "STATE", e.state, "DIR", e.dir, "CAP", e.capacity())
	}
	refused := func(t *testing.T, e *updEnv, dir, edit, want string) {
		t.Helper()
		e.write("fake/config-edit", replacer(e, dir).Replace(edit))
		if code, out := e.run(); code != 1 {
			t.Fatalf("exit %d, want 1\n%s", code, out)
		}
		st := e.wantStatus("failed", "break a safety rule")
		if !strings.Contains(strings.ToLower(fmtReason(st)), strings.ToLower(want)) {
			t.Errorf("reason = %v, want %q", st["reason"], want)
		}
		e.wantUntouched()
		if e.count(`^compose start`) != 0 {
			t.Error("a candidate that breaks the rule was started")
		}
	}
	t.Run("a moved directory, read-only, is fine", func(t *testing.T) {
		t.Parallel()
		e, _ := setup(t)
		if code, out := e.run(); code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		e.wantStatus("updated", "")
	})
	t.Run("the exact directory by a link, read-only, is fine", func(t *testing.T) {
		t.Parallel()
		e, dir := setup(t)
		e.write("fake/config-edit", replacer(e, dir).Replace(`(.services.taskto.volumes[] | select(.target == "/restore-drill") | .source) = "{linkdrill}"`))
		if code, out := e.run(); code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		e.wantStatus("updated", "")
	})
	for name, tc := range map[string]struct{ edit, want string }{
		"the server mounts it writable":                       {`(.services.taskto.volumes[] | select(.target == "/restore-drill") | .read_only) = false`, "restore drill report directory"},
		"the server mounts it a second time, writable":        {`.services.taskto.volumes += [{type: "bind", source: "DRILL", target: "/w"}]`, "restore drill report directory"},
		"the server mounts it a second time by a link":        {`.services.taskto.volumes += [{type: "bind", source: "{linkdrill}", target: "/w"}]`, "restore drill report directory"},
		"the server mounts a directory above it, read-only":   {`.services.taskto.volumes += [{type: "bind", source: "DIR/drill", target: "/a", read_only: true}]`, "restore drill report directory"},
		"the server mounts a directory inside it, read-only":  {`.services.taskto.volumes += [{type: "bind", source: "DRILL/inner", target: "/i", read_only: true}]`, "restore drill report directory"},
		"the server has a secret that is a file inside it":    {`.services.taskto.secrets = [{source: "s", target: "/run/secrets/s"}] | .secrets.s = {file: "DRILL/drill.json"}`, "restore drill report directory"},
		"the server has a config that is a file inside it":    {`.services.taskto.configs = [{source: "c", target: "/c"}] | .configs.c = {file: "DRILL/drill.json"}`, "restore drill report directory"},
		"another service mounts it read-only":                 {`.services.caddy.volumes += [{type: "bind", source: "DRILL", target: "/r", read_only: true}]`, "other than the server"},
		"another service mounts it by a link":                 {`.services.caddy.volumes += [{type: "bind", source: "{linkdrill}", target: "/r", read_only: true}]`, "other than the server"},
		"another service mounts a directory above it":         {`.services.caddy.volumes += [{type: "bind", source: "DIR", target: "/r", read_only: true}]`, "other than the server"},
		"another service mounts a directory inside it":        {`.services.caddy.volumes += [{type: "bind", source: "DRILL/inner", target: "/r", read_only: true}]`, "other than the server"},
		"another service has it through a secret":             {`.services.caddy.secrets = [{source: "s"}] | .secrets.s.file = "DRILL/drill.json"`, "other than the server"},
		"the worker mounts it":                                {`.services["cli-worker"].volumes += [{type: "bind", source: "DRILL", target: "/r", read_only: true}]`, "host path"},
		"the drill mount's source is an unrelated directory":  {`(.services.taskto.volumes[] | select(.target == "/restore-drill") | .source) = "DIR/unrelated"`, "restore drill report directory"},
		"the drill mount is a named volume":                   {`(.services.taskto.volumes[] | select(.target == "/restore-drill") | .type) = "volume"`, "restore drill report directory"},
		"the capacity directory is mounted where the drill's": {`(.services.taskto.volumes[] | select(.target == "/restore-drill") | .source) = "CAP"`, "restore drill report directory"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e, dir := setup(t)
			refused(t, e, dir, tc.edit, tc.want)
		})
	}
	for name, env := range map[string]string{
		"the updater's state":          "STATE",
		"a directory inside the state": "STATE/drill",
		"the public directory":         "STATE/public",
		"the request directory":        "STATE/request",
		"a directory above the state":  "DIR",
		"the capacity report":          "CAP",
		"inside the capacity report":   "CAP/drill",
		"above the capacity report":    "DIR/capacity",
	} {
		t.Run("the drill directory is "+name, func(t *testing.T) {
			t.Parallel()
			e, dir := setup(t)
			e.extra = []string{"TASKTO_RESTORE_DRILL_REPORT=" + replacer(e, dir).Replace(env), "TASKTO_CAPACITY_REPORT=" + e.capacity()}
			refused(t, e, dir, `.`, "place of its own")
		})
	}
	t.Run("the setting in install.env is the one checked", func(t *testing.T) {
		t.Parallel()
		e := newUpdEnv(t)
		e.release(updNew, "", false, false)
		moved := filepath.Join(e.dir, "moved-drill")
		b, _ := os.ReadFile(e.install)
		e.write("etc/install.env", string(b)+"TASKTO_RESTORE_DRILL_REPORT='"+moved+"'\n")
		refused(t, e, moved, `.services.taskto.volumes += [{type: "bind", source: "`+moved+`", target: "/w"}]`, "restore drill report directory")
	})
}

func TestRestoreDrillSafetyChecksRunningDrillMounts(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"read-only", "writable", "another service", "above it", "inside it", "an unrelated source at /restore-drill"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			e := newUpdEnv(t)
			dir := e.drillDir()
			if err := os.MkdirAll(filepath.Join(dir, "inner"), 0o755); err != nil {
				t.Fatal(err)
			}
			want := ""
			switch kind {
			case "writable":
				e.mutate(updOld, "drillwrite")
				want = "restore drill report directory"
			case "an unrelated source at /restore-drill":
				e.mutate(updOld, "drillsource")
				want = "restore drill report directory"
			case "above it":
				e.mutate(updOld, "extrabind")
				e.write("fake/extra-bind", filepath.Dir(dir)+" false\n")
				want = "restore drill report directory"
			case "inside it":
				e.mutate(updOld, "extrabind")
				e.write("fake/extra-bind", filepath.Join(dir, "inner")+" false\n")
				want = "restore drill report directory"
			case "another service":
				data, _ := json.Marshal([]map[string]any{{"Type": "bind", "Source": dir, "Destination": "/r", "RW": false}})
				e.write("fake/caddy-mounts", string(data))
				want = "other than the server"
			}
			cmd := e.command()
			cmd.Args[1] = filepath.Join(filepath.Dir(e.script), "safety-check.sh")
			cmd.Env = append(cmd.Env, "TASKTO_ROOT="+e.srv, "TASKTO_RESTORE_DRILL_REPORT="+dir)
			out, err := cmd.CombinedOutput()
			t.Logf("safety-check: %v\n%s", err, out)
			if want == "" {
				if err != nil || !strings.Contains(string(out), "OK") {
					t.Fatalf("the drill directory read-only: %v\n%s", err, out)
				}
				return
			}
			if err == nil || !strings.Contains(string(out), want) {
				t.Fatalf("unsafe mount accepted or the wrong reason (want %q): %v\n%s", want, err, out)
			}
		})
	}
}
