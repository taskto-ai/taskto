//go:build unix

package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"taskto.ai/taskto/internal/hostreport"
)

type drillEnv struct {
	t                                         *testing.T
	dir, fake, tmp, bin, report, work, script string
	lock, install                             string
	extra                                     []string
}

func newDrillEnv(t *testing.T) *drillEnv {
	t.Helper()
	needTools(t, "bash", "jq", "flock", "timeout")
	made, err := os.MkdirTemp("", "drill")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(made) })
	dir, err := filepath.EvalSymlinks(made)
	if err != nil {
		t.Fatal(err)
	}
	e := &drillEnv{t: t, dir: dir}
	e.fake, e.tmp, e.bin = e.sub("fake"), e.sub("tmp"), e.sub("bin")
	e.report = filepath.Join(dir, "drill", "report")
	e.work = filepath.Join(dir, "drill", "work")
	e.lock = filepath.Join(dir, "lock")
	e.install = filepath.Join(dir, "install.env")
	e.script, _ = filepath.Abs(filepath.Join("..", "..", "deploy", "taskto-restore-drill.sh"))
	fake, err := os.ReadFile(filepath.Join("testdata", "fake-docker-drill"))
	if err != nil {
		t.Fatal(err)
	}
	e.put("bin/docker", string(fake), 0o755)
	e.put("install.env", "TASKTO_BACKUPS=on\nTASKTO_REGISTRY=registry.example/taskto-ai\nTASKTO_VERSION=v1.2.3\n", 0o644)
	e.snapshotAge(3600 * time.Second)
	return e
}

func (e *drillEnv) sub(name string) string {
	p := filepath.Join(e.dir, name)
	if err := os.MkdirAll(p, 0o755); err != nil {
		e.t.Fatal(err)
	}
	return p
}

func (e *drillEnv) put(name, content string, mode os.FileMode) {
	e.t.Helper()
	p := filepath.Join(e.dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), mode); err != nil {
		e.t.Fatal(err)
	}
}

func (e *drillEnv) steer(name, content string) { e.t.Helper(); e.put("fake/"+name, content, 0o644) }

func (e *drillEnv) snapshotAge(age time.Duration) {
	e.t.Helper()
	e.snapshotAt(time.Now().Add(-age).UTC().Format("2006-01-02T15:04:05.123456789Z07:00"))
}

func (e *drillEnv) snapshotAt(at string) {
	e.t.Helper()
	e.steer("snapshots", `[{"short_id":"abc12345","time":"`+at+`"}]`+"\n")
}

func (e *drillEnv) shim(name, body string) {
	e.t.Helper()
	e.put("bin/"+name, "#!/bin/sh\n"+body+"\n", 0o755)
}

func (e *drillEnv) command(args ...string) *exec.Cmd {
	cmd := exec.Command("bash", append([]string{e.script}, args...)...)
	cmd.Dir = e.dir
	cmd.Env = append([]string{
		"PATH=" + e.bin + string(os.PathListSeparator) + os.Getenv("PATH"), "HOME=" + e.dir, "TMPDIR=" + e.tmp,
		"FAKE_DIR=" + e.fake, "DOCKER=" + filepath.Join(e.bin, "docker"),
		"TASKTO_UPDATE_INSTALL_ENV=" + e.install, "TASKTO_RESTORE_DRILL_LOCK=" + e.lock,
		"TASKTO_RESTORE_DRILL_REPORT=" + e.report, "TASKTO_RESTORE_DRILL_WORK=" + e.work,
		"TASKTO_RESTORE_DRILL_COMPOSE_DIR=" + e.dir,
		"TASKTO_RESTORE_DRILL_OWNER=" + strconv.Itoa(os.Getuid()), "TASKTO_RESTORE_DRILL_TRUSTED_ROOT=" + e.dir,
		"TASKTO_RESTORE_DRILL_POLL=0.1", "TASKTO_RESTORE_DRILL_HEALTH_TIMEOUT=2", "TASKTO_RESTORE_DRILL_DOCKER_TIMEOUT=10",
		"RESTIC_PASSWORD=production-restic-password", "TASKTO_SERVER_KEY=production-server-key",
	}, e.extra...)
	return cmd
}

func (e *drillEnv) run(args ...string) (int, string) {
	e.t.Helper()
	out, err := e.command(args...).CombinedOutput()
	return e.finished(err), string(out)
}

func (e *drillEnv) finished(err error) int {
	e.t.Helper()
	code := 0
	if err != nil {
		var ee *exec.ExitError
		if !errors.As(err, &ee) {
			e.t.Fatal(err)
		}
		code = ee.ExitCode()
	}
	if left, _ := os.ReadDir(e.tmp); len(left) != 0 {
		e.t.Errorf("the drill left %d files in its temporary directory", len(left))
	}
	return code
}

func (e *drillEnv) calls() []string {
	b, _ := os.ReadFile(filepath.Join(e.fake, "calls"))
	return strings.FieldsFunc(string(b), func(r rune) bool { return r == '\n' })
}

func (e *drillEnv) lines(name string) []string {
	b, _ := os.ReadFile(filepath.Join(e.fake, name))
	return strings.FieldsFunc(string(b), func(r rune) bool { return r == '\n' })
}

func (e *drillEnv) drill() hostreport.Drill {
	e.t.Helper()
	raw, err := os.ReadFile(filepath.Join(e.report, "drill.json"))
	if err != nil {
		e.t.Fatal(err)
	}
	if len(raw) >= 512 {
		e.t.Errorf("%d bytes, the drill writes under 512", len(raw))
	}
	d, err := hostreport.ParseDrill(raw)
	if err != nil {
		e.t.Fatalf("the reader refuses the report: %v\n%s", err, raw)
	}
	if o := hostreport.ClassifyDrill(d, time.Now()); o.State != hostreport.StateCurrent {
		e.t.Errorf("the reader calls the report %v, want current\n%s", o.State, raw)
	}
	info, err := os.Stat(filepath.Join(e.report, "drill.json"))
	if err != nil || info.Mode().Perm() != 0o644 {
		e.t.Errorf("drill.json mode %v %v, want 644", info.Mode().Perm(), err)
	}
	return d
}

func (e *drillEnv) nothingLeft() {
	e.t.Helper()
	if got := e.lines("containers"); len(got) != 0 {
		e.t.Errorf("containers left: %v", got)
	}
	if got := e.lines("volumes"); len(got) != 0 {
		e.t.Errorf("volumes left: %v", got)
	}
	if entries, _ := os.ReadDir(e.work); len(entries) != 0 {
		e.t.Errorf("%d entries left in the staging directory", len(entries))
	}
	if entries, _ := filepath.Glob(filepath.Join(e.report, ".drill.*")); len(entries) != 0 {
		e.t.Errorf("temporary files left in the report directory: %v", entries)
	}
}

func TestRestoreDrillPassesAndWritesTheReportOfTheDocumentedFormat(t *testing.T) {
	t.Parallel()
	e := newDrillEnv(t)
	e.snapshotAt(time.Now().Add(-90 * time.Minute).In(time.FixedZone("x", 2*3600)).Format("2006-01-02T15:04:05.999999999-07:00"))
	code, out := e.run()
	if code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	d := e.drill()
	if d.Result != hostreport.DrillPassed {
		t.Fatalf("result %v\n%s", d.Result, out)
	}
	if age := *d.SnapshotAgeSeconds; age < 5400-30 || age > 5400+30 {
		t.Errorf("snapshot age %d, want about 5400", age)
	}
	if *d.Bytes != 4096 || *d.VerifyMS != 5 || *d.RestoreMS < 50 || *d.HealthyMS < 0 || *d.FetchMS < 0 {
		t.Errorf("fields %d %d %d %d %d", *d.Bytes, *d.VerifyMS, *d.RestoreMS, *d.HealthyMS, *d.FetchMS)
	}
	e.nothingLeft()
	if got := strings.TrimSpace(strings.Join(e.lines("restore-stdin"), "")); got != strconv.Itoa(len("ARCHIVE-OF-THE-LATEST-SNAPSHOT")) {
		t.Errorf("the restore read %q bytes of the fetched snapshot", got)
	}
	if info, err := os.Stat(e.work); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("the staging directory: %v %v, want 700", info, err)
	}
	if !strings.Contains(out, "verify integrity: pass") {
		t.Errorf("the verification's lines aren't shown\n%s", out)
	}
}

func TestRestoreDrillResultCodes(t *testing.T) {
	t.Parallel()
	known := func(d hostreport.Drill, fields ...string) {
		t.Helper()
		have := map[string]bool{
			"snapshot_age_seconds": d.SnapshotAgeSeconds != nil, "fetch_ms": d.FetchMS != nil, "restore_ms": d.RestoreMS != nil,
			"verify_ms": d.VerifyMS != nil, "healthy_ms": d.HealthyMS != nil, "bytes": d.Bytes != nil,
		}
		want := map[string]bool{}
		for _, f := range fields {
			want[f] = true
		}
		for f, ok := range have {
			if ok != want[f] {
				t.Errorf("%s present = %v, want %v", f, ok, want[f])
			}
		}
	}
	cases := []struct {
		name   string
		steer  map[string]string
		result hostreport.DrillResultCode
		fields []string
		left   bool
	}{
		{"no snapshot", map[string]string{"snapshots": "[]\n"}, hostreport.DrillNoSnapshot, nil, false},
		{"the snapshots can't be listed", map[string]string{"fail": "snapshots\n"}, hostreport.DrillRestoreFailed, nil, false},
		{"the snapshot can't be fetched", map[string]string{"fail": "dump latest\n"}, hostreport.DrillRestoreFailed, []string{"snapshot_age_seconds"}, false},
		{"the fetch is empty", map[string]string{"dump-empty": ""}, hostreport.DrillRestoreFailed, []string{"snapshot_age_seconds"}, false},
		{"the restore fails", map[string]string{"restore-fail": ""}, hostreport.DrillRestoreFailed, []string{"snapshot_age_seconds", "fetch_ms"}, false},
		{"the verification refuses", map[string]string{"verify-fail": ""}, hostreport.DrillVerifyFailed, []string{"snapshot_age_seconds", "fetch_ms"}, false},
		{"the server can't start", map[string]string{"fail": "run -d\n"}, hostreport.DrillNotHealthy, []string{"snapshot_age_seconds", "fetch_ms", "restore_ms", "verify_ms", "bytes"}, false},
		{"the server isn't healthy", map[string]string{"unhealthy": ""}, hostreport.DrillNotHealthy, []string{"snapshot_age_seconds", "fetch_ms", "restore_ms", "verify_ms", "bytes"}, false},
		{"the server has no owner", map[string]string{"needed": "true"}, hostreport.DrillNoOwner, []string{"snapshot_age_seconds", "fetch_ms", "restore_ms", "verify_ms", "bytes", "healthy_ms"}, false},
		{"the size can't be read", map[string]string{"size": "many\n"}, hostreport.DrillRestoreFailed, []string{"snapshot_age_seconds", "fetch_ms", "restore_ms", "verify_ms"}, false},
		{"the scratch copy can't be removed", map[string]string{"rm-stuck": "^taskto-restore-drill-[0-9]{14}-[0-9]+$\n"}, hostreport.DrillCleanupFailed, []string{"snapshot_age_seconds", "fetch_ms", "restore_ms", "verify_ms", "bytes", "healthy_ms"}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newDrillEnv(t)
			for name, content := range c.steer {
				e.steer(name, content)
			}
			code, out := e.run()
			if code != 1 {
				t.Errorf("exit %d, want 1\n%s", code, out)
			}
			d := e.drill()
			if d.Result != c.result {
				t.Errorf("result %v, want %v\n%s", d.Result, c.result, out)
			}
			known(d, c.fields...)
			if !c.left {
				e.nothingLeft()
			} else if got := e.lines("containers"); len(got) != 1 {
				t.Errorf("containers %v, want only the one that is stuck", got)
			}
		})
	}
}

func TestRestoreDrillStopsAndCleansUpWhenInterrupted(t *testing.T) {
	t.Parallel()
	e := newDrillEnv(t)
	e.steer("unhealthy", "")
	e.extra = []string{"TASKTO_RESTORE_DRILL_HEALTH_TIMEOUT=120"}
	cmd := e.command()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	for !strings.Contains(strings.Join(e.calls(), "\n"), "inspect -f") {
		if ctx.Err() != nil {
			_ = cmd.Process.Kill()
			t.Fatal("the drill never reached the server's health")
		}
		time.Sleep(50 * time.Millisecond)
	}
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if code := e.finished(cmd.Wait()); code == 0 {
		t.Error("an interrupted drill exits 0")
	}
	if d := e.drill(); d.Result != hostreport.DrillInterrupted {
		t.Errorf("result %v, want interrupted", d.Result)
	}
	e.nothingLeft()
}

func TestRestoreDrillGivesTheDrillContainersNoSecretsAndNoNetwork(t *testing.T) {
	t.Parallel()
	e := newDrillEnv(t)
	if code, out := e.run(); code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	runs := 0
	for _, call := range e.calls() {
		args := strings.Fields(call)
		if len(args) == 0 {
			continue
		}
		for _, secret := range []string{"production-restic-password", "production-server-key", "RESTIC", "SERVER_KEY", "--env-file", "--privileged", "--network host", "docker.sock", "/srv/taskto", "--volumes-from"} {
			if strings.Contains(call, secret) {
				t.Errorf("%q is in a call: %s", secret, call)
			}
		}
		if strings.Contains(call, e.report) || strings.Contains(call, "/restore-drill") || strings.Contains(call, "/capacity-report") {
			t.Errorf("a call mentions the report directory: %s", call)
		}
		if args[0] != "run" {
			continue
		}
		runs++
		if !strings.Contains(call, "--network none") || !strings.Contains(call, "--cap-drop ALL") || !strings.Contains(call, "no-new-privileges:true") {
			t.Errorf("a container with a network or capabilities: %s", call)
		}
		if !strings.Contains(call, "--name taskto-restore-drill-") || !strings.Contains(call, "--label ai.taskto.restore-drill=") {
			t.Errorf("a container with no per-run name and label: %s", call)
		}
		restore := regexp.MustCompile(`--name taskto-restore-drill-[0-9]{14}-[0-9]+-restore `).MatchString(call)
		for i, a := range args {
			if strings.HasPrefix(a, "registry.example/") {
				break
			}
			if a == "-e" && args[i+1] != "TASKTO_AGENT=false" && (!restore || args[i+1] != "TASKTO_REMOVALS_LOG_DIR=/removals-log") {
				t.Errorf("an environment variable in a drill container: %s", args[i+1])
			}
			if a == "-v" && !regexp.MustCompile(`^taskto-restore-drill-[0-9]{14}-[0-9]+:/data(:ro)?$`).MatchString(args[i+1]) &&
				(!restore || args[i+1] != "taskto_removals-log:/removals-log:ro") {
				t.Errorf("a mount that isn't the scratch volume: %s", args[i+1])
			}
		}
	}
	if runs != 3 {
		t.Errorf("%d drill containers, want the restore, the size and the server", runs)
	}
}

func TestRestoreDrillRemovesOnlyWhatItMade(t *testing.T) {
	t.Parallel()
	e := newDrillEnv(t)
	e.steer("containers", "taskto-taskto-1\ntaskto-restore-drill-20200101000000-77\ntaskto-restore-drill-20200101000000-77-restore\ntaskto-restore-drill-lookalike\n")
	e.steer("labelled", "taskto-restore-drill-20200101000000-77\ntaskto-restore-drill-20200101000000-77-restore\ntaskto-taskto-1\n")
	e.steer("volumes", "taskto_data\ntaskto-restore-drill-20200101000000-77\n")
	e.steer("vlabelled", "taskto-restore-drill-20200101000000-77\ntaskto_data\n")
	if code, out := e.run(); code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	if got := strings.Join(e.lines("containers"), " "); got != "taskto-taskto-1 taskto-restore-drill-lookalike" {
		t.Errorf("containers left: %s", got)
	}
	if got := strings.Join(e.lines("volumes"), " "); got != "taskto_data" {
		t.Errorf("volumes left: %s", got)
	}
	for _, call := range e.calls() {
		args := strings.Fields(call)
		switch {
		case len(args) > 1 && args[0] == "rm", len(args) > 2 && args[0] == "volume" && args[1] == "rm":
			if name := args[len(args)-1]; !strings.HasPrefix(name, "taskto-restore-drill-") || name == "taskto-restore-drill-lookalike" {
				t.Errorf("removed something it didn't make: %s", call)
			}
		case args[0] == "stop", args[0] == "kill", args[0] == "system", strings.Contains(call, "prune"):
			t.Errorf("a call that reaches beyond the drill: %s", call)
		}
	}
}

func TestRestoreDrillNeverTouchesTheLiveInstall(t *testing.T) {
	t.Parallel()
	e := newDrillEnv(t)
	e.run()
	for _, call := range e.calls() {
		args := strings.Fields(call)
		if args[0] == "compose" && !strings.Contains(call, "run --rm -T backup snapshots --latest 1 --json") && !strings.Contains(call, "run --rm -T backup dump latest /taskto.tar") {
			t.Errorf("a compose call that isn't a read of the backup repository: %s", call)
		}
		if strings.Contains(call, "taskto_data") || strings.Contains(call, "compose up") || strings.Contains(call, "compose down") || strings.Contains(call, "restart") {
			t.Errorf("a call that reaches the live install: %s", call)
		}
	}
}

func TestRestoreDrillWritesOnlyInADirectoryOnlyItsOwnerCanWrite(t *testing.T) {
	t.Parallel()
	for name, prepare := range map[string]func(e *drillEnv){
		"the directory is writable by others": func(e *drillEnv) {
			e.sub("drill/report")
			_ = os.Chmod(e.report, 0o777)
		},
		"a directory above is writable by its group": func(e *drillEnv) {
			e.sub("drill/report")
			_ = os.Chmod(filepath.Dir(e.report), 0o775)
		},
		"the directory is a link into a directory others can write": func(e *drillEnv) {
			shared := e.sub("shared")
			_ = os.Chmod(shared, 0o777)
			e.sub("drill")
			_ = os.Symlink(filepath.Join(shared, "report"), e.report)
		},
		"the staging directory is writable by others": func(e *drillEnv) {
			e.sub("drill/report")
			e.sub("drill/work")
			_ = os.Chmod(e.work, 0o777)
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newDrillEnv(t)
			prepare(e)
			code, out := e.run()
			if code != 1 || !strings.Contains(out, "no drill") {
				t.Errorf("exit %d, want 1 and no drill\n%s", code, out)
			}
			if len(e.calls()) != 0 {
				t.Errorf("Docker was called: %v", e.calls())
			}
			if _, err := os.Stat(filepath.Join(e.report, "drill.json")); err == nil {
				t.Error("a report was written")
			}
		})
	}
}

func TestRestoreDrillWritesWholeOrNotAtAll(t *testing.T) {
	t.Parallel()
	old := `{"version":1,"collected":"2026-01-01T00:00:00Z","result":"no_snapshot"}` + "\n"
	for name, shim := range map[string]string{"the rename fails": "mv", "the sync fails": "sync", "the mode fails": "chmod"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			e := newDrillEnv(t)
			e.put("drill/report/drill.json", old, 0o644)
			e.shim(shim, "exit 1")
			code, out := e.run()
			if code != 1 || !strings.Contains(out, "can't write") {
				t.Errorf("exit %d, want 1 and a reason\n%s", code, out)
			}
			got, _ := os.ReadFile(filepath.Join(e.report, "drill.json"))
			if string(got) != old {
				t.Errorf("the old report was changed: %q", got)
			}
			if entries, _ := os.ReadDir(e.report); len(entries) != 1 {
				t.Errorf("%d entries left, want only drill.json", len(entries))
			}
			e.nothingLeft()
		})
	}
}

func TestRestoreDrillCreatesItsDirectoriesOnlyAfterCheckingThem(t *testing.T) {
	t.Parallel()
	e := newDrillEnv(t)
	if code, out := e.run(); code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	for dir, mode := range map[string]os.FileMode{e.report: 0o755, e.work: 0o700} {
		if info, err := os.Stat(dir); err != nil || info.Mode().Perm() != mode {
			t.Errorf("%s: %v %v, want %v", dir, info, err, mode)
		}
	}
}

func TestRestoreDrillDoesNothingWithBackupsOff(t *testing.T) {
	t.Parallel()
	e := newDrillEnv(t)
	e.put("install.env", "TASKTO_BACKUPS=off\nTASKTO_REGISTRY=r\nTASKTO_VERSION=v1\n", 0o644)
	code, out := e.run()
	if code != 0 || !strings.Contains(out, "backups are off") {
		t.Errorf("exit %d\n%s", code, out)
	}
	if len(e.calls()) != 0 {
		t.Errorf("Docker was called: %v", e.calls())
	}
	if _, err := os.Stat(filepath.Join(e.report, "drill.json")); err == nil {
		t.Error("a report was written")
	}
}

func TestRestoreDrillNeedsAnImageToRestoreWith(t *testing.T) {
	t.Parallel()
	e := newDrillEnv(t)
	e.put("install.env", "TASKTO_BACKUPS=on\n", 0o644)
	code, out := e.run()
	if code != 1 || !strings.Contains(out, "don't name an image") || len(e.calls()) != 0 {
		t.Errorf("exit %d, calls %v\n%s", code, e.calls(), out)
	}
}

func TestRestoreDrillRunsOneAtATime(t *testing.T) {
	t.Parallel()
	e := newDrillEnv(t)
	f, err := os.OpenFile(e.lock, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	code, out := e.run()
	if code != 0 || !strings.Contains(out, "another run is going") || len(e.calls()) != 0 {
		t.Errorf("exit %d, calls %v\n%s", code, e.calls(), out)
	}
}

func TestRestoreDrillTakesNoArguments(t *testing.T) {
	t.Parallel()
	e := newDrillEnv(t)
	for _, args := range [][]string{{"--now"}, {"/etc/passwd"}} {
		if code, _ := e.run(args...); code != 2 {
			t.Errorf("%v: exit %d, want 2", args, code)
		}
	}
	if len(e.calls()) != 0 {
		t.Error("a run with an argument called Docker")
	}
}

func TestRestoreDrillDeployFilesAgree(t *testing.T) {
	t.Parallel()
	service := readRepoFile(t, "deploy/taskto-restore-drill.service")
	timer := readRepoFile(t, "deploy/taskto-restore-drill.timer")
	if !strings.Contains(service, "ExecStart=/usr/local/sbin/taskto-restore-drill\n") || !strings.Contains(service, "Type=oneshot") {
		t.Error("the service doesn't run /usr/local/sbin/taskto-restore-drill once")
	}
	if !strings.Contains(timer, "OnCalendar=*-*-01 03:30:00") || !strings.Contains(timer, "Persistent=true") {
		t.Error("the timer isn't monthly")
	}
	if strings.Contains(service, "/restore-drill") || strings.Contains(service, "ReadWritePaths") {
		t.Error("the service mounts or opens the report directory other than through the script")
	}
	runbook := readRepoFile(t, "deploy/INSTALL.md")
	install := readRepoFile(t, "docs/install.md")
	for name, text := range map[string]string{"deploy/INSTALL.md": runbook, "docs/install.md": install} {
		for _, want := range []string{"taskto-restore-drill", "TASKTO_RESTORE_DRILL_REPORT", "TASKTO_RESTORE_DRILL_SOURCE"} {
			if !strings.Contains(text, want) {
				t.Errorf("%s doesn't say %q", name, want)
			}
		}
	}
	for _, f := range []string{"taskto-restore-drill.sh", "taskto-restore-drill.service", "taskto-restore-drill.timer"} {
		if !strings.Contains(runbook, f) {
			t.Errorf("the runbook doesn't install %s", f)
		}
	}
	if !strings.Contains(install, "systemctl enable --now taskto-restore-drill.timer") {
		t.Error("docs/install.md doesn't say how to turn the timer on")
	}
	if strings.Contains(runbook, "/etc/taskto/restore-drill") {
		t.Error("the runbook still writes the old one-line drill file")
	}
	ci := readRepoFile(t, ".github/workflows/ci.yml")
	if !strings.Contains(ci, "deploy/taskto-restore-drill.sh") || !strings.Contains(ci, "cmd/taskto/testdata/fake-docker-drill") {
		t.Error("CI's shellcheck doesn't cover the drill and its fake Docker")
	}
	script := readRepoFile(t, "deploy/taskto-restore-drill.sh")
	if strings.Contains(script, "docker.sock") || strings.Contains(script, "--env-file") || strings.Contains(script, "--privileged") {
		t.Error("the script reaches for the Docker socket, an environment file or privileges")
	}
}

func TestRestoreDrillReplaysTheRemovalsLogReadOnlyOrSaysItHasNone(t *testing.T) {
	t.Parallel()
	for _, withLog := range []bool{true, false} {
		e := newDrillEnv(t)
		if withLog {
			e.steer("volumes", "taskto_removals-log\n")
		}
		code, out := e.run()
		if code != 0 {
			t.Fatalf("with the log %v: exit %d\n%s", withLog, code, out)
		}
		if d := e.drill(); d.Result != hostreport.DrillPassed {
			t.Errorf("with the log %v: result %v, want passed", withLog, d.Result)
		}
		var restore string
		for _, call := range e.calls() {
			if strings.HasPrefix(call, "run ") && strings.Contains(call, " restore -verify ") {
				restore = call
			}
			if strings.HasPrefix(call, "run ") && !strings.Contains(call, " restore -verify ") && strings.Contains(call, "removals") {
				t.Errorf("a drill container other than the restore has the removals log: %s", call)
			}
			if strings.HasPrefix(call, "volume rm") && strings.Contains(call, "taskto_removals-log") {
				t.Errorf("the drill removed the removals log: %s", call)
			}
		}
		mounted := strings.Contains(restore, "-v taskto_removals-log:/removals-log:ro -e TASKTO_REMOVALS_LOG_DIR=/removals-log ")
		flagged := strings.Contains(restore, " -without-removals-log ")
		if withLog && (!mounted || flagged) {
			t.Errorf("with the log, the restore = %s", restore)
		}
		if !withLog && (mounted || !flagged || !strings.Contains(out, "no removals log volume")) {
			t.Errorf("without the log, the restore = %s\n%s", restore, out)
		}
		if withLog && !slices.Contains(e.lines("volumes"), "taskto_removals-log") {
			t.Error("the removals log's volume is gone")
		}
	}
}
