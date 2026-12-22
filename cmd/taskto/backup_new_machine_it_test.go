//go:build unix

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/backup"
	"taskto.ai/taskto/internal/config"
)

type itPerson struct {
	addr    string
	cookies []*http.Cookie
}

func (p *itPerson) send(t *testing.T, method, path string, body, out any) {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, "http://"+p.addr+path, bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	for _, c := range p.cookies {
		req.Header.Add("Cookie", c.Name+"="+c.Value)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var reply bytes.Buffer
	if _, err := reply.ReadFrom(resp.Body); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode >= 300 {
		t.Fatalf("%s %s = %d: %s", method, path, resp.StatusCode, &reply)
	}
	if set := resp.Cookies(); len(set) > 0 {
		p.cookies = set
	}
	if out != nil {
		if err := json.Unmarshal(reply.Bytes(), out); err != nil {
			t.Fatalf("%s %s: %v: %s", method, path, err, &reply)
		}
	}
}

func (p *itPerson) invite(t *testing.T, email string) (user int64) {
	t.Helper()
	var invite struct{ Token string }
	p.send(t, http.MethodPost, "/api/workspaces/1/invites", map[string]string{"email": email, "role": "member"}, &invite)
	var me struct{ User struct{ ID int64 } }
	(&itPerson{addr: p.addr}).send(t, http.MethodPost, "/api/invites/accept",
		map[string]string{"token": invite.Token, "name": "Someone", "password": "fake-member-password"}, &me)
	return me.User.ID
}

func (p *itPerson) remove(t *testing.T, user int64) {
	t.Helper()
	p.send(t, http.MethodDelete, fmt.Sprintf("/api/workspaces/1/members/%d", user), struct{}{}, nil)
}

func itPipe(t *testing.T, ctx context.Context, env []string, restic, snapshot, bin string, args ...string) (string, error) {
	t.Helper()
	dump := exec.CommandContext(ctx, restic, "dump", snapshot, "/taskto.tar")
	dump.Env = env
	var dumpErr, out bytes.Buffer
	dump.Stderr = &dumpErr
	pipe, err := dump.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	to := exec.CommandContext(ctx, bin, append(args, "-")...)
	to.Env, to.Stdin, to.Stdout, to.Stderr = env, pipe, &out, &out
	if err := dump.Start(); err != nil {
		t.Fatal(err)
	}
	toErr := to.Run()
	if err := dump.Wait(); err != nil && toErr == nil {
		t.Fatalf("restic dump: %v\n%s", err, &dumpErr)
	}
	return out.String(), toErr
}

func TestAppendOnlyBackupAndRestoreOnANewMachineKeepsRemovedPeopleOut(t *testing.T) {
	if os.Getenv("TASKTO_BACKUP_IT") == "" {
		t.Skip("set TASKTO_BACKUP_IT=1 (with restic and rest-server installed) to run the new machine's restore test")
	}
	restic := itTool(t, "TASKTO_RESTIC", "restic")
	restServer := itTool(t, "TASKTO_REST_SERVER", "rest-server")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	dir := t.TempDir()
	bin := filepath.Join(dir, "taskto")
	if out, err := exec.CommandContext(ctx, "go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}

	logs := captureLog(t)
	old := filepath.Join(dir, "old-machine")
	cfg := config.Default()
	cfg.Addr = "127.0.0.1:0"
	cfg.DataDir = filepath.Join(old, "data")
	cfg.RemovalsLogDir = filepath.Join(old, "removals")
	addr, stop := startRun(t, cfg)
	token := setupTokenLine.FindStringSubmatch(logs.String())
	if token == nil {
		t.Fatal("no setup token in the log")
	}
	owner := &itPerson{addr: addr}
	owner.send(t, http.MethodPost, "/api/setup", map[string]string{"email": "owner@example.com", "name": "Owner",
		"password": "fake-owner-password", "workspace_name": "Home", "setup_token": token[1]}, nil)
	before, after := owner.invite(t, "before@example.com"), owner.invite(t, "after@example.com")

	restAddr, repos := itRestServer(t, ctx, dir, restServer)
	repo := fmt.Sprintf("rest:http://%s:%s@%s/%s/", itRestUser, itRestPassword, restAddr, itRestUser)
	server := itResticEnv(dir, repo, "TASKTO_DATA_DIR="+cfg.DataDir, "TASKTO_REMOVALS_LOG_DIR="+cfg.RemovalsLogDir)
	itRun(t, ctx, server, restic, "init")
	nightly := func() {
		itRun(t, ctx, server, bin, "backup-schedule", "-now", "-restic", restic)
		if st, ok, err := backup.ReadStatus(cfg.DataDir); err != nil || !ok || st.Health(time.Now()) != backup.HealthOK {
			t.Fatalf("status = %+v, %v, %v", st, ok, err)
		}
	}
	nightly()
	owner.remove(t, before)
	nightly()
	owner.remove(t, after)
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(old); err != nil {
		t.Fatal(err)
	}

	ids := itSnapshots(t, ctx, server, restic)
	if len(ids) != 2 {
		t.Fatalf("snapshots = %v, want two", ids)
	}
	restore := func(name, snapshot string) {
		t.Helper()
		machine := filepath.Join(dir, name)
		data, removalsDir := filepath.Join(machine, "data"), filepath.Join(machine, "removals")
		env := itResticEnv(dir, repo, "TASKTO_DATA_DIR="+data, "TASKTO_REMOVALS_LOG_DIR="+removalsDir)
		if out, err := itPipe(t, ctx, env, restic, "latest", bin, "restore-removals-log"); err != nil {
			t.Fatalf("%s: restore-removals-log: %v\n%s", name, err, out)
		}
		out, err := itPipe(t, ctx, env, restic, snapshot, bin, "restore", "-verify", "-require-sealed")
		if err != nil {
			t.Fatalf("%s: restore: %v\n%s", name, err, out)
		}
		if !strings.Contains(out, "removals are known only up to ") {
			t.Errorf("%s: the restore doesn't say which removals it can't know:\n%s", name, out)
		}
		d := restoredDB(t, data)
		if count(t, d, `SELECT count(*) FROM memberships WHERE user_id = ?`, before) != 0 {
			t.Errorf("%s: a member removed before the last backup came back", name)
		}
		if count(t, d, `SELECT count(*) FROM memberships WHERE user_id = ?`, after) != 1 {
			t.Errorf("%s: the member removed after the last backup should be back: nothing in the repository knows of it", name)
		}
		if err := d.Close(); err != nil {
			t.Fatal(err)
		}
		restored := cfg
		restored.DataDir, restored.RemovalsLogDir = data, removalsDir
		addr, stop := startRun(t, restored)
		(&itPerson{addr: addr}).send(t, http.MethodPost, "/api/login",
			map[string]string{"email": "owner@example.com", "password": "fake-owner-password"}, nil)
		if err := stop(); err != nil {
			t.Fatal(err)
		}
	}
	restore("the-newest-snapshot", "latest")
	restore("an-older-snapshot", ids[0])

	host := itResticEnv(dir, filepath.Join(repos, itRestUser))
	itRun(t, ctx, host, restic, "rewrite", "--forget", "--new-time", time.Now().AddDate(0, 0, -100).Format(time.DateTime), ids[0])
	itRun(t, ctx, host, restic, "forget", "--keep-within=90d", "--prune")
	if got := itSnapshots(t, ctx, host, restic); len(got) != 1 || got[0] != ids[1] {
		t.Fatalf("snapshots after the backup host's cleanup = %v, want only the newest, %s", got, ids[1])
	}
	restore("after-the-cleanup", "latest")
}
