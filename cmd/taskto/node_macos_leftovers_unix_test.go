//go:build unix

package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const (
	fakePrivileged = `#!/bin/sh
if [ "$1" = launchctl ] && [ "$2" = print ]; then
	target=$3
	case "$target" in
	system | gui/[0-9]*)
		case "$target" in
		*/*/*) ;;
		*) exit 0 ;;
		esac
		;;
	esac
	[ -e "$FAKE_LOADED/$(printf %s "$target" | tr / _)" ] && exit 0
	exit 113
fi
case "$*" in
*"$FS_ROOT"* | *"$TASKTO_CI_INSTALL_CLAIM"*) exec "$@" ;;
esac
echo "$*" >>"$FAKE_LOG"
exit 0
`
	fakeDirectoryTool = `#!/bin/sh
if [ "$2" = -list ]; then
	name=${3#/}
	[ -f "$FAKE_DSCL/$name" ] && cat "$FAKE_DSCL/$name"
	exit 0
fi
echo "dscl $*" >>"$FAKE_LOG"
exit 0
`
)

type leftoversRig struct {
	t      *testing.T
	script string
	dir    string
	fs     string
	claim  string
	loaded string
	dscl   string
	log    string
}

func newLeftoversRig(t *testing.T) *leftoversRig {
	t.Helper()
	needTools(t, "bash")
	root, _ := filepath.Abs(filepath.Join("..", ".."))
	dir := t.TempDir()
	r := &leftoversRig{t: t, script: filepath.Join(root, ".github", "scripts", "macos-ci-leftovers.sh"), dir: dir,
		fs: filepath.Join(dir, "fs"), claim: filepath.Join(dir, "claim"), loaded: filepath.Join(dir, "loaded"), dscl: filepath.Join(dir, "records"), log: filepath.Join(dir, "log")}
	for _, d := range []string{r.fs, r.loaded, r.dscl} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, d := range []string{"Library/Application Support", "Library/LaunchDaemons", "Library/LaunchAgents", "Library/Logs", "etc/newsyslog.d"} {
		if err := os.MkdirAll(filepath.Join(r.fs, d), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range map[string]string{"sudo": fakePrivileged, "dscl": fakeDirectoryTool} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func (r *leftoversRig) run(mode string) (string, error) {
	r.t.Helper()
	return r.runAs("7", mode)
}

func (r *leftoversRig) runAs(runID, mode string) (string, error) {
	r.t.Helper()
	cmd := exec.Command("bash", r.script, mode)
	cmd.Env = append(os.Environ(), "GITHUB_RUN_ID="+runID, "GITHUB_RUN_ATTEMPT=1", "GITHUB_JOB=go-macos-full-install", "PRIVILEGED_SUDO="+filepath.Join(r.dir, "sudo"), "DSCL="+filepath.Join(r.dir, "dscl"), "FS_ROOT="+r.fs,
		"TASKTO_CI_INSTALL_CLAIM="+r.claim, "FAKE_LOADED="+r.loaded, "FAKE_DSCL="+r.dscl, "FAKE_LOG="+r.log)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (r *leftoversRig) path(rel string) string { return filepath.Join(r.fs, rel) }

func (r *leftoversRig) exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func (r *leftoversRig) put(rel string) string {
	r.t.Helper()
	path := r.path(rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		r.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		r.t.Fatal(err)
	}
	return path
}

func (r *leftoversRig) logged() string {
	data, _ := os.ReadFile(r.log)
	return string(data)
}

func TestClaimInstallRecordsTheJobsOwnershipOnlyWhereNoProductionNameIsInUse(t *testing.T) {
	clean := newLeftoversRig(t)
	if out, err := clean.run("claim-install"); err != nil {
		t.Fatalf("a runner with nothing of the node was refused: %v\n%s", err, out)
	}
	if !clean.exists(clean.claim) {
		t.Fatal("the claim was not recorded")
	}
	if out, err := clean.run("claim-install"); err == nil || !strings.Contains(out, "already there") {
		t.Errorf("a second claim passed: %v\n%s", err, out)
	}

	cases := map[string]func(r *leftoversRig){
		"a daemon plist":   func(r *leftoversRig) { r.put("Library/LaunchDaemons/ai.taskto.node.plist") },
		"the node's state": func(r *leftoversRig) { r.put("Library/Application Support/taskto/node/install.json") },
		"a run directory":  func(r *leftoversRig) { r.put("private/var/run/taskto-node/socket") },
		"a loaded system job": func(r *leftoversRig) {
			r.put("Library/Logs/unrelated.log")
			touch(t, filepath.Join(r.loaded, "system_ai.taskto.node"))
		},
		"the role account": func(r *leftoversRig) { touch(t, filepath.Join(r.dscl, "Users"), "_taskto-node\n") },
	}
	for name, setup := range cases {
		r := newLeftoversRig(t)
		setup(r)
		out, err := r.run("claim-install")
		if err == nil {
			t.Errorf("%s: the claim was made over it:\n%s", name, out)
		}
		if r.exists(r.claim) {
			t.Errorf("%s: a claim was recorded for a runner that is not clean", name)
		}
		if strings.Contains(r.logged(), "rm ") || strings.Contains(r.logged(), "-delete") || strings.Contains(r.logged(), "bootout") {
			t.Errorf("%s: the claim step removed something:\n%s", name, r.logged())
		}
	}
}

func touch(t *testing.T, path string, content ...string) {
	t.Helper()
	body := strings.Join(content, "")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCleanInstallLeavesTheNodesProductionNamesAloneWithoutTheJobsClaim(t *testing.T) {
	r := newLeftoversRig(t)
	plist := r.put("Library/LaunchDaemons/ai.taskto.node.plist")
	state := r.put("Library/Application Support/taskto/node/install.json")
	touch(t, filepath.Join(r.loaded, "system_ai.taskto.node"))
	touch(t, filepath.Join(r.dscl, "Users"), "_taskto-node\n")
	staged := r.put("Library/taskto-ci-programs/taskto")
	out, err := r.run("clean-install")
	if !r.exists(plist) || !r.exists(state) {
		t.Errorf("clean-install removed the node's production names with no claim:\n%s", out)
	}
	if strings.Contains(r.logged(), "bootout system/ai.taskto.node") || strings.Contains(r.logged(), "-delete /Users/_taskto-node") {
		t.Errorf("clean-install booted out or deleted the production job or account with no claim:\n%s", r.logged())
	}
	if !strings.Contains(out, "left alone") {
		t.Errorf("clean-install did not say it left them alone: %v\n%s", err, out)
	}
	if r.exists(staged) {
		t.Errorf("clean-install did not remove the job's own taskto-ci- names")
	}
}

func TestCleanInstallLeavesTheProductionNamesAloneUnderAnEarlierRunsClaim(t *testing.T) {
	r := newLeftoversRig(t)
	if out, err := r.runAs("6", "claim-install"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	plist := r.put("Library/LaunchDaemons/ai.taskto.node.plist")
	touch(t, filepath.Join(r.loaded, "system_ai.taskto.node"))
	touch(t, filepath.Join(r.dscl, "Users"), "_taskto-node\n")
	if out, err := r.runAs("7", "claim-install"); err == nil {
		t.Errorf("a claim was made over an install that is already there:\n%s", out)
	}
	out, _ := r.runAs("7", "clean-install")
	if !r.exists(plist) {
		t.Errorf("clean-install removed an install under an earlier run's claim:\n%s", out)
	}
	if strings.Contains(r.logged(), "bootout system/ai.taskto.node") || strings.Contains(r.logged(), "-delete /Users/_taskto-node") {
		t.Errorf("clean-install booted out or deleted the job or account under an earlier run's claim:\n%s", r.logged())
	}
	if !r.exists(r.claim) {
		t.Errorf("the earlier run's claim was released by another run")
	}
}

func TestCleanInstallRemovesTheProductionNamesTheJobClaimedAndThenTheClaim(t *testing.T) {
	r := newLeftoversRig(t)
	if out, err := r.run("claim-install"); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	plist := r.put("Library/LaunchDaemons/ai.taskto.node.plist")
	state := r.put("Library/Application Support/taskto/node/install.json")
	log := r.put("Library/Logs/taskto-node.log")
	touch(t, filepath.Join(r.loaded, "system_ai.taskto.node"))
	touch(t, filepath.Join(r.dscl, "Users"), "_taskto-node\n")
	out, _ := r.run("clean-install")
	for _, path := range []string{plist, state, log} {
		if r.exists(path) {
			t.Errorf("%s was not removed:\n%s", path, out)
		}
	}
	if !strings.Contains(r.logged(), "bootout system/ai.taskto.node") || !strings.Contains(r.logged(), "-delete /Users/_taskto-node") {
		t.Errorf("the claimed job and account were not removed:\n%s", r.logged())
	}
}

func TestCleanNeverRemovesTheSudoersBackupAndSaysSo(t *testing.T) {
	r := newLeftoversRig(t)
	backup := r.put("Library/taskto-ci-sudoers/1.rules")
	staged := r.put("Library/taskto-ci-programs/taskto")
	out, err := r.run("clean")
	if !r.exists(backup) {
		t.Errorf("clean removed the only copy of the runner's sudoers rules:\n%s", out)
	}
	if r.exists(staged) {
		t.Errorf("clean left the staged programs")
	}
	if err == nil || !strings.Contains(out, "keeping") {
		t.Errorf("clean did not report the backup it kept: %v\n%s", err, out)
	}
}
