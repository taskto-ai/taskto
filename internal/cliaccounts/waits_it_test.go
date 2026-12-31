//go:build unix

package cliaccounts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/providers"
	"taskto.ai/taskto/internal/schedule"
)

func waitSidecar(t *testing.T, handler http.Handler) *agentrt.Client {
	t.Helper()
	return waitSidecarWithFile(t, handler, "")
}

func waitSidecarWithFile(t *testing.T, handler http.Handler, cfg string) *agentrt.Client {
	t.Helper()
	dir := sidecarDir(t, handler)
	if cfg == "" {
		cfg = filepath.Join(dir, "models.json")
		if err := os.WriteFile(cfg, []byte(`{"providers":[{"id":"cli-claude","kind":"cli","name":"Claude Code","cli":"claude","models":[{"id":"default","name":"Default"}]}]}`), 0600); err != nil {
			t.Fatal(err)
		}
	}
	rt, _ := startSidecar(t, dir, cfg)
	return rt
}

func sidecarDir(t *testing.T, handler http.Handler) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "wait-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	l, err := net.Listen("unix", filepath.Join(dir, "tools.sock"))
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: handler, ReadHeaderTimeout: time.Second}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	return dir
}

func startSidecar(t *testing.T, dir, cfg string) (*agentrt.Client, func()) {
	t.Helper()
	socket := filepath.Join(dir, "agent.sock")
	cmd := exec.Command("node", "../../agent/dist/test-entry.js")
	cmd.Env = append(os.Environ(), "TASKTO_AGENT_PROVIDERS="+cfg, "TASKTO_AGENT_TOOLS_SOCKET="+filepath.Join(dir, "tools.sock"), "TASKTO_AGENT_DB="+filepath.Join(dir, "agent.db"), "TASKTO_AGENT_SOCKET="+socket)
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	kill := sync.OnceFunc(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	t.Cleanup(kill)
	rt := agentrt.New(socket)
	eventually(t, "sidecar did not start", func() bool { return rt.Healthy(t.Context()) == nil })
	return rt, kill
}

func latestEntry(ctx context.Context, rt *agentrt.Client, conversation int64) (int64, error) {
	raw, err := rt.Entries(ctx, conversation, 0, 50)
	if err != nil {
		return 0, err
	}
	var page struct {
		Entries []struct {
			ID   int64
			Kind string
		}
	}
	if err := json.Unmarshal(raw, &page); err != nil {
		return 0, err
	}
	for i := len(page.Entries) - 1; i >= 0; i-- {
		if page.Entries[i].Kind != "taskto.note" {
			return page.Entries[i].ID, nil
		}
	}
	return 0, errors.New("no entry")
}

func TestRealAgentLimitWait(t *testing.T) {
	if os.Getenv("TASKTO_AGENT_IT") != "1" {
		t.Skip("requires built sidecar")
	}
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Claude)
	e.owner.connectAccount("claude-2")
	e.owner.setSwitching(map[string]any{"enabled": true, "wait_for_limit": true, "queue": []map[string]any{{"account": "claude-2"}, {"account": "claude"}}})
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	rt := waitSidecar(t, e.tools)
	svc := conversations.New(e.db, func(context.Context) (conversations.Runtime, error) { return conversations.Client(rt), nil })
	t.Cleanup(func() { _ = svc.Close(context.Background()) })
	sch := schedule.New(e.db, access.New(e.db, nil), schedule.Options{})
	if err := svc.EnableSettling(sch); err != nil {
		t.Fatal(err)
	}
	svc.SetPolicy(agentpolicy.New(e.db))
	svc.SetAccountSelector(e.svc)
	e.svc.SetLimitWaits(svc)
	e.svc.SetModelWriter(ModelWriter{Revision: func(ctx context.Context, id int64) (int64, error) {
		m, err := rt.Model(ctx, id)
		return m.Revision, err
	}})
	r, ok, err := e.svc.load(ctx, e.owner.id, ref{cli: cliworker.Claude})
	if err != nil || !ok {
		t.Fatal(err)
	}
	model := agentrt.ModelRef{Provider: "cli-claude", ModelID: "default", Account: r.selection()}
	id, err := rt.CreateConversationOn(ctx, model)
	if err != nil {
		t.Fatal(err)
	}
	var conv int64
	if err := e.db.QueryRow(`INSERT INTO conversations (owner_id,workspace_id,agent_id,usage_mark) VALUES (?,?,?,0) RETURNING id`, e.owner.id, e.ws, id).Scan(&conv); err != nil {
		t.Fatal(err)
	}
	config := e.dirs(e.owner.id).Config(cliworker.Claude)
	clitest.WriteScenario(t, config, clitest.Scenario{Fail: "You've hit your usage limit · resets 3pm"})
	sub, err := rt.Submit(ctx, id, agentrt.Input{Content: "finish the draft", Capability: fmt.Sprintf("conv-%d", conv)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rt.Wait(ctx, sub); err != nil {
		t.Fatal(err)
	}
	wait, err := sch.Find(ctx, e.db, e.owner.id, conversations.KindLimitWait, itoa(conv))
	if err != nil || wait.State != schedule.StatePending {
		t.Fatalf("missing wait: %+v %v", wait, err)
	}
	if d := time.Until(wait.RunAt); d < 59*time.Minute || d > 61*time.Minute {
		t.Fatalf("unexpected wait %v", d)
	}
	stale, err := latestEntry(ctx, rt, id)
	if err != nil {
		t.Fatal(err)
	}
	current, err := rt.Model(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = rt.Continue(ctx, id, strings.Repeat("a", 32), current.Revision, model, stale, func(b *agentrt.ContinueBody) { b.LimitTurn = "an-earlier-turn" })
	var refused *agentrt.StatusError
	if !errors.As(err, &refused) || refused.Code != http.StatusConflict || refused.Reason != "moved" {
		t.Fatalf("a continue naming another turn was not refused: %v", err)
	}
	clitest.WriteScenario(t, config, clitest.Scenario{Answer: "draft ready"})
	if _, err := e.db.Exec(`UPDATE cli_accounts SET limits_at=NULL,limits=NULL WHERE id=?`, r.id); err != nil {
		t.Fatal(err)
	}
	wait.RunAt = time.Now()
	if _, err := sch.Reschedule(ctx, e.db, wait); err != nil {
		t.Fatal(err)
	}
	sch.RunDue(ctx)
	sch.RunDue(ctx)
	eventually(t, "limited reply did not resume", func() bool {
		var count int
		return e.db.QueryRow(`SELECT count(*) FROM continue_attempts WHERE state='settled' AND wait_count=1`).Scan(&count) == nil && count == 1
	})
	messages, err := rt.Messages(ctx, id)
	if err != nil || !strings.Contains(fmt.Sprint(messages), "draft ready") {
		t.Fatalf("reply = %+v %v", messages, err)
	}
	state, err := rt.Model(ctx, id)
	if err != nil || state.ModelRef != model {
		t.Fatalf("changed account: %+v %v", state, err)
	}
}

func TestRealAgentRecordsTheCodingOutcomeForEachSubmission(t *testing.T) {
	if os.Getenv("TASKTO_AGENT_IT") != "1" {
		t.Skip("requires built sidecar")
	}
	e := newTurnEnv(t)
	cases := map[string]cliworker.Event{
		"ok":               {Status: cliworker.StatusOK},
		"failed":           {Status: cliworker.StatusFailed},
		"login_required":   {Status: cliworker.StatusLoginRequired},
		"limit":            {Status: cliworker.StatusFailed, Limited: true},
		"stopped":          {Status: cliworker.StatusStopped},
		"approval_expired": {Status: cliworker.StatusOK, ApprovalExpired: true},
		"effects_unknown":  {Status: cliworker.StatusFailed, EffectsUnknown: true},
	}
	rt := waitSidecar(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req turnRequest
		if r.URL.Path != "/cli/turn" || json.NewDecoder(r.Body).Decode(&req) != nil {
			t.Errorf("unexpected request %s", r.URL.Path)
			w.WriteHeader(400)
			return
		}
		event, ok := cases[req.Prompt]
		if !ok {
			t.Errorf("unexpected prompt %q", req.Prompt)
			w.WriteHeader(400)
			return
		}
		event.Type = cliworker.EventDone
		event.Text = "done"
		event.Seq = 1
		_ = json.NewEncoder(w).Encode(event)
	}))
	svc := conversations.New(e.db, func(context.Context) (conversations.Runtime, error) { return conversations.Client(rt), nil })
	t.Cleanup(func() { _ = svc.Close(context.Background()) })
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	for want := range cases {
		t.Run(want, func(t *testing.T) {
			id, err := rt.CreateConversationOn(ctx, agentrt.ModelRef{Provider: "cli-claude", ModelID: "default"})
			if err != nil {
				t.Fatal(err)
			}
			sub, err := rt.Submit(ctx, id, agentrt.Input{Content: want, Capability: "test", Unattended: true})
			if err != nil {
				t.Fatal(err)
			}
			ref := conversations.Ref{Workspace: e.ws, User: e.owner.id, OriginKey: fmt.Sprintf("routine-run:%d", id)}
			if err = e.db.QueryRow(`INSERT INTO conversations (owner_id,workspace_id,agent_id,origin_kind,origin,origin_submission) VALUES (?,?,?,'routine',?,?) RETURNING id`, ref.User, ref.Workspace, id, ref.OriginKey, sub).Scan(&ref.Conversation); err != nil {
				t.Fatal(err)
			}
			for _, wait := range []time.Duration{10 * time.Second, 0} {
				out, err := svc.Outcome(ctx, ref, sub, wait)
				if err != nil || !out.Settled || string(out.Result) != want || out.Succeeded() != (want == "ok") || (want == "failed" && out.Reply != "done") {
					t.Fatalf("wait %s: %+v, %v", wait, out, err)
				}
			}
		})
	}
}

func TestRealAgentLateWorkerRefreshesTheRuntimeAndMissingModelFails(t *testing.T) {
	if os.Getenv("TASKTO_AGENT_IT") != "1" {
		t.Skip("requires built sidecar")
	}
	e := newTurnEnvIn(t, Container, nil)
	dir, err := os.MkdirTemp("", "late-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "worker.sock")
	e.swappable().use(RemoteWorker(cliworker.NewRemote(socket)))
	e.svc.StartReconcile()
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	var rt *agentrt.Client
	feed, err := providers.NewFeed(providers.NewStore(e.db, nil), providers.FeedConfig{Dir: filepath.Join(dir, "agent"), CLI: e.svc.Providers(), Reload: func(ctx context.Context) error {
		_, err := rt.ReloadProviders(ctx)
		return err
	}})
	if err != nil {
		t.Fatal(err)
	}
	if err := feed.Write(ctx); err != nil {
		t.Fatal(err)
	}
	rt = waitSidecarWithFile(t, e.tools, feed.Path())
	if c, err := rt.Models(ctx); err != nil || len(c.Providers) != 0 {
		t.Fatalf("initial models: %+v, %v", c, err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		e.svc.WatchProviders(ctx, feed.SyncCLI)
	}()
	defer func() { cancel(); <-done }()
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	counted := &countedWorker{}
	counted.offer(map[cliworker.CLI]bool{cliworker.Claude: true}, false)
	server := &http.Server{Handler: counted.answer(e.worker.Handler()), ReadHeaderTimeout: time.Second}
	go func() { _ = server.Serve(ln) }()
	defer func() { _ = server.Close() }()
	await := func(want string) {
		t.Helper()
		eventually(t, "waiting for "+want, func() bool {
			got := feed.Instance()
			if len(got) != 1 || got[0].Provider != want {
				return false
			}
			c, err := rt.Models(ctx)
			return err == nil && len(c.Providers) == 1 && c.Providers[0].ID == want
		})
	}
	await("cli-claude")
	e.owner.connect(cliworker.Claude)
	r, ok, err := e.svc.load(ctx, e.owner.id, ref{cli: cliworker.Claude})
	if err != nil || !ok {
		t.Fatal(err)
	}
	model := agentrt.ModelRef{Provider: "cli-claude", ModelID: "default", Account: r.selection()}
	id, err := rt.CreateConversationOn(ctx, model)
	if err != nil {
		t.Fatal(err)
	}
	var conv int64
	if err := e.db.QueryRow("INSERT INTO conversations (owner_id,workspace_id,agent_id,usage_mark) VALUES (?,?,?,0) RETURNING id", e.owner.id, e.ws, id).Scan(&conv); err != nil {
		t.Fatal(err)
	}
	clitest.WriteScenario(t, e.dirs(e.owner.id).Config(cliworker.Claude), clitest.Scenario{Answer: "worker is ready"})
	send := func(text string) agentrt.Settled {
		t.Helper()
		sub, err := rt.Submit(ctx, id, agentrt.Input{Content: text, Capability: fmt.Sprintf("conv-%d", conv)})
		if err != nil {
			t.Fatal(err)
		}
		end, err := rt.Wait(ctx, sub)
		if err != nil {
			t.Fatal(err)
		}
		return end
	}
	if end := send("hello"); end.Status != "done" {
		t.Fatalf("late worker: %+v", end)
	}
	if msgs, err := rt.Messages(ctx, id); err != nil || !strings.Contains(fmt.Sprint(msgs), "worker is ready") {
		t.Fatalf("reply: %+v %v", msgs, err)
	}
	counted.offer(map[cliworker.CLI]bool{cliworker.Codex: true}, false)
	await("cli-codex")
	if end := send("again"); end.Status != "unanswered" || end.Reason != "no_model" {
		t.Fatalf("missing model: %+v", end)
	}
	stream, err := rt.Watch(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream.Close() }()
	event, err := stream.Next()
	if err != nil || !strings.Contains(string(event.Raw), `"reason":"no_model"`) {
		t.Fatalf("missing failure in stream: %s %v", event.Raw, err)
	}
}
