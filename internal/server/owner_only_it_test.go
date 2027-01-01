//go:build unix

package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentpolicy/policytest"
	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/providers"
)

const privateFigure = "zanzibar is forty two"

type realChats struct {
	*stack
	agent *agentrt.Client
	svc   *conversations.Service
}

func newRealChats(t *testing.T) *realChats {
	t.Helper()
	if os.Getenv("TASKTO_AGENT_IT") != "1" {
		t.Skip("set TASKTO_AGENT_IT=1 to run the agent sidecar integration tests")
	}
	dir, err := os.MkdirTemp("", "taskto-own-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	r := &realChats{agent: agentrt.New(filepath.Join(dir, "agent.sock"))}
	r.stack = newStackDB(t, func(o *Options, sqlDB *sql.DB) {
		r.svc = conversations.New(sqlDB, func(context.Context) (conversations.Runtime, error) { return conversations.Client(r.agent), nil })
		r.svc.SetPolicy(policytest.Recording(sqlDB))
		r.svc.SetContinueModels(func(context.Context, conversations.Principal, func(providers.Choice) bool) ([]providers.Choice, error) {
			return []providers.Choice{{Provider: "script", Models: []providers.ModelChoice{{ID: "script-1"}}}}, nil
		})
		r.svc.SetCapabilities(o.Tools.Capability)
		r.svc.SetChildCapabilities(o.Tools.ChildCapability)
		spaces := access.New(sqlDB, nil)
		r.svc.SetPrivateSpaceCheck(spaces.IsPrivateTo)
		if err := r.svc.EnableChildren(t.Context(), o.Scheduler, spaces); err != nil {
			t.Fatal(err)
		}
		o.Conversations = r.svc
		o.Tools.SetConversations(r.svc)
		o.Search.SetConversations(r.svc)
		t.Cleanup(func() { _ = r.svc.Close(context.Background()) })
	})
	r.serveTools(dir)
	r.startSidecar(dir)
	return r
}

func (r *realChats) serveTools(dir string) {
	r.t.Helper()
	listener, err := net.Listen("unix", filepath.Join(dir, "tools.sock"))
	if err != nil {
		r.t.Fatal(err)
	}
	srv := &http.Server{Handler: r.tools, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(listener) }()
	r.t.Cleanup(func() { _ = srv.Close() })
}

func (r *realChats) startSidecar(dir string) {
	r.t.Helper()
	entry, err := filepath.Abs("../../agent/dist/test-entry.js")
	if err != nil {
		r.t.Fatal(err)
	}
	config := filepath.Join(dir, "providers.json")
	if err := os.WriteFile(config, []byte(`{"providers":[{"id":"script","kind":"script"}]}`), 0o600); err != nil {
		r.t.Fatal(err)
	}
	cmd := exec.Command("node", entry)
	cmd.Env = append(os.Environ(),
		"TASKTO_AGENT_SOCKET="+filepath.Join(dir, "agent.sock"),
		"TASKTO_AGENT_DB="+filepath.Join(dir, "agent.db"),
		"TASKTO_AGENT_PROVIDERS="+config,
		agentrt.ToolsEnv+"="+filepath.Join(dir, "tools.sock"),
		"TASKTO_AGENT_SCRIPT_TOKENS_PER_SECOND=0",
	)
	if err := cmd.Start(); err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	r.until("the sidecar answers", func() bool {
		ctx, cancel := context.WithTimeout(r.t.Context(), time.Second)
		defer cancel()
		return r.agent.Healthy(ctx) == nil
	})
}

func (r *realChats) until(what string, done func() bool) {
	r.t.Helper()
	for deadline := time.Now().Add(20 * time.Second); !done(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			r.t.Fatalf("timed out waiting until %s", what)
		}
	}
}

func (r *realChats) at(conversation int64, rest string) string {
	return fmt.Sprintf("/api/workspaces/%d/conversations/%d%s", r.one, conversation, rest)
}

func (r *realChats) open() int64 {
	r.t.Helper()
	code, out := r.browser(r.alice.cookie, http.MethodPost, fmt.Sprintf("/api/workspaces/%d/conversations", r.one), map[string]any{})
	if code != http.StatusCreated {
		r.t.Fatalf("a new conversation = %d %v", code, out)
	}
	return id(out["id"])
}

func (r *realChats) say(conversation int64, message map[string]any) {
	r.t.Helper()
	code, out := r.browser(r.alice.cookie, http.MethodPost, r.at(conversation, "/messages"), message)
	if code != http.StatusAccepted {
		r.t.Fatalf("the message = %d %v", code, out)
	}
	ctx, cancel := context.WithTimeout(r.t.Context(), 20*time.Second)
	defer cancel()
	if settled, err := r.agent.Wait(ctx, id(out["submission_id"])); err != nil || settled.Status != "done" {
		r.t.Fatalf("the turn = %+v, %v", settled, err)
	}
}

func (r *realChats) saying(content string) int64 {
	r.t.Helper()
	conversation := r.open()
	r.say(conversation, map[string]any{"content": content})
	return conversation
}

func (r *realChats) childOf(parent int64, text string) int64 {
	r.t.Helper()
	jobs, err := json.Marshal([]map[string]any{{"title": "Part", "key": "part", "prompt": "repeat " + text}})
	if err != nil {
		r.t.Fatal(err)
	}
	r.say(parent, map[string]any{"content": "delegate-many:" + string(jobs), "delegate": true, "request_id": "part"})
	r.until("the child is done", func() bool {
		r.sched.RunDue(r.t.Context())
		return r.scalar(`SELECT count(*) FROM conversation_children WHERE parent_id = ? AND state = 'done'`, parent) == 1
	})
	return r.scalar(`SELECT c.id FROM conversations c JOIN conversation_children b ON c.origin = 'child:' || b.id WHERE b.parent_id = ?`, parent)
}

func (r *realChats) text(conversation int64) string {
	r.t.Helper()
	code, out := r.browser(r.alice.cookie, http.MethodGet, r.at(conversation, "/messages"), nil)
	if code != http.StatusOK {
		r.t.Fatalf("the owner's messages = %d %v", code, out)
	}
	return fmt.Sprint(out)
}

func (r *realChats) marked(conversation int64) bool {
	r.t.Helper()
	return r.scalar(`SELECT owner_only_content FROM conversations WHERE id = ?`, conversation) == 1
}

type chatFamily map[string]int64

func (r *realChats) spread(source int64, word string) chatFamily {
	r.t.Helper()
	return chatFamily{
		"source":   source,
		"searched": r.saying(fmt.Sprintf(`tool:search_conversations {"query":%q}`, word)),
		"linked":   r.saying(fmt.Sprintf("see /w/%d/conversations/%d", r.one, source)),
		"child":    r.childOf(source, word),
	}
}

func (r *realChats) carry(chats chatFamily, word string) {
	r.t.Helper()
	for way, conversation := range chats {
		if !strings.Contains(r.text(conversation)+r.rawEntries(conversation), word) {
			r.t.Fatalf("the %s conversation doesn't hold the text, so it proves nothing", way)
		}
	}
}

func (r *realChats) rawEntries(conversation int64) string {
	r.t.Helper()
	raw, err := r.agent.Entries(r.t.Context(), r.scalar(`SELECT agent_id FROM conversations WHERE id = ?`, conversation), 0, 50)
	if err != nil {
		r.t.Fatal(err)
	}
	return string(raw)
}

func (r *realChats) closedToBob(chats chatFamily) {
	r.t.Helper()
	for way, conversation := range chats {
		code, out := r.browser(r.alice.cookie, http.MethodPut, r.at(conversation, fmt.Sprintf("/members/%d", r.bob.id)), map[string]any{"role": "viewer"})
		if code != http.StatusConflict || out["code"] != "conversation_private_attachments" {
			r.t.Errorf("sharing the %s conversation = %d %v, want conversation_private_attachments", way, code, out)
		}
		for _, view := range []string{"/messages", "/entries"} {
			if code, out := r.browser(r.bob.cookie, http.MethodGet, r.at(conversation, view), nil); code != http.StatusNotFound || strings.Contains(fmt.Sprint(out), "zanzibar") {
				r.t.Errorf("a second member reads %s of the %s conversation: %d %v", view, way, code, out)
			}
		}
	}
}

func (r *realChats) openToBob(chats chatFamily, word string) {
	r.t.Helper()
	for way, conversation := range chats {
		if r.marked(conversation) {
			r.t.Errorf("the ordinary %s conversation is marked", way)
		}
		if way == "linked" {
			continue
		}
		if code, out := r.browser(r.alice.cookie, http.MethodPut, r.at(conversation, fmt.Sprintf("/members/%d", r.bob.id)), map[string]any{"role": "viewer"}); code != http.StatusOK {
			r.t.Errorf("sharing the ordinary %s conversation = %d %v", way, code, out)
			continue
		}
		if code, out := r.browser(r.bob.cookie, http.MethodGet, r.at(conversation, "/messages"), nil); code != http.StatusOK || way == "source" && !strings.Contains(fmt.Sprint(out), word) {
			r.t.Errorf("a second member reads the ordinary %s conversation: %d %v", way, code, out)
		}
	}
}

func (r *realChats) adopt() {
	r.t.Helper()
	r.exec(`UPDATE conversation_children SET disposition = 'adopted'`)
}

func (r *realChats) asBeforeTheUpgrade() {
	r.t.Helper()
	r.exec(`UPDATE conversations SET owner_only_content = 0, owner_only_scan = 1`)
}

func TestRealAgentTextAboutAPersonalFileIsClosedToOthersWhereverItGoes(t *testing.T) {
	r := newRealChats(t)
	private := r.spread(r.saying(fmt.Sprintf("%s, see [plan](/w/%d/files/plan)", privateFigure, r.one)), "zanzibar")
	ordinary := r.spread(r.saying("the walrus sleeps"), "walrus")
	r.adopt()
	r.carry(private, "zanzibar")
	r.carry(ordinary, "walrus")

	for way, conversation := range private {
		if !r.marked(conversation) {
			t.Errorf("the %s conversation has no mark", way)
		}
	}
	r.closedToBob(private)
	r.openToBob(ordinary, "walrus")
}

func TestRealAgentOlderConversationsAreClosedToOthersBeforeAndAfterTheirClassification(t *testing.T) {
	r := newRealChats(t)
	private := r.spread(r.saying(fmt.Sprintf("%s, see [plan](/w/%d/files/plan)", privateFigure, r.one)), "zanzibar")
	ordinary := r.spread(r.saying("the walrus sleeps"), "walrus")
	r.adopt()
	r.carry(private, "zanzibar")

	r.asBeforeTheUpgrade()
	r.closedToBob(private)

	r.asBeforeTheUpgrade()
	r.svc.StartLegacyClassification()
	r.until("every conversation is classified", func() bool {
		return r.scalar(`SELECT count(*) FROM conversations WHERE owner_only_scan = 1`) == 0
	})
	for way, conversation := range private {
		if !r.marked(conversation) {
			t.Errorf("the older %s conversation has no mark", way)
		}
	}
	r.closedToBob(private)
	r.openToBob(ordinary, "walrus")
}

func TestRealAgentAnOlderChatIsSettledFromWhatTheRuntimeKept(t *testing.T) {
	r := newRealChats(t)
	reading := func(space int64) string { return fmt.Sprintf(`tool:list_docs {"space_id":%d}`, space) }
	plain := r.saying("the walrus sleeps")
	want := map[int64]string{
		plain:                              "none",
		r.saying(reading(r.team)):          "none",
		r.saying(reading(r.alice.private)): "read",
		r.saying(`tool:search_conversations {"query":"walrus"}`):          "possible",
		r.saying(fmt.Sprintf("see /w/%d/conversations/%d", r.one, plain)): "possible",
	}
	parent := r.saying("a parent")
	want[r.childOf(parent, "walrus")], want[parent] = "possible", "possible"

	r.exec(`DELETE FROM conversation_private_reads`)
	r.exec(`INSERT INTO private_reads_to_settle (conversation_id) SELECT id FROM conversations`)
	r.svc.StartLegacyClassification()
	r.until("every older chat is settled", func() bool { return r.scalar(`SELECT count(*) FROM private_reads_to_settle`) == 0 })
	for conversation, level := range want {
		code, out := r.browser(r.alice.cookie, http.MethodGet, r.at(conversation, "/share-availability"), nil)
		if code != http.StatusOK || out["private_reads"] != level {
			t.Errorf("share-availability = %d %v, want %s: %s", code, out, level, r.rawEntries(conversation))
		}
	}
}
