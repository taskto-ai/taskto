package computermodels

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/nodemodels"
	"taskto.ai/taskto/internal/nodes"
	"taskto.ai/taskto/internal/providers"
)

const (
	mine       = 1
	fromApp    = 2
	fromChild  = 3
	routine    = 4
	others     = 5
	held       = 6
	mineToo    = 7
	computer   = 9
	soon       = 5 * time.Second
	hello      = `{"model":"qwen","messages":[{"role":"user","content":"hi"}]}`
	firstChunk = `{"choices":[{"index":0,"delta":{"content":"hel"},"finish_reason":null}]}`
)

type computers struct {
	mu    sync.Mutex
	id    int64
	err   error
	chat  func(ctx context.Context, event func([]byte) error) error
	calls int
	known map[string]bool
	load  func(ctx context.Context) error
	loads []string
}

func (c *computers) ModelAccess(_ context.Context, user, workspace, node int64) (int64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return 0, c.err
	}
	if user != 1 || workspace != 1 || node != computer {
		return 0, nodes.ErrModelRefused
	}
	return c.id, nil
}

func (c *computers) ModelChat(ctx context.Context, _, _ int64, _ nodemodels.Chat, event func([]byte) error) error {
	c.mu.Lock()
	c.calls++
	chat := c.chat
	c.mu.Unlock()
	return chat(ctx, event)
}

func (c *computers) set(change func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	change()
}

func (c *computers) asked() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.calls
}

type rig struct {
	t         *testing.T
	db        *sql.DB
	computers *computers
	srv       *httptest.Server
}

func newRig(t *testing.T) *rig {
	t.Helper()
	d, err := db.Open(t.Context(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if _, err := dbtest.Migrate(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	r := &rig{t: t, db: d, computers: &computers{id: 1, chat: func(_ context.Context, event func([]byte) error) error { return event([]byte(firstChunk)) }}}
	r.exec(`INSERT INTO users(id,email,name,password_hash) VALUES(1,'a@example.com','a','x'),(2,'b@example.com','b','x')`)
	r.exec(`INSERT INTO workspaces(id,name) VALUES(1,'a'),(2,'b')`)
	r.exec(`INSERT INTO memberships(workspace_id,user_id,role) VALUES(1,1,'member'),(1,2,'member')`)
	for id, c := range map[int]struct {
		owner int
		kind  any
	}{mine: {1, nil}, mineToo: {1, nil}, fromApp: {1, "app"}, fromChild: {1, "child"}, routine: {1, "routine"}, others: {2, nil}, held: {1, nil}} {
		var origin any
		if c.kind != nil {
			origin = fmt.Sprintf("%s:%d", c.kind, id)
		}
		r.exec(`INSERT INTO conversations(id,workspace_id,owner_id,agent_id,origin,origin_kind) VALUES(?,1,?,?,?,?)`, id, c.owner, id+100, origin, c.kind)
	}
	r.exec(`UPDATE conversations SET tools_held=1 WHERE id=?`, held)
	r.srv = httptest.NewServer(New(Options{DB: d, Policy: agentpolicy.New(d), Computers: r.computers, Recheck: 10 * time.Millisecond, Authorize: func(q *http.Request) (conversations.Principal, error) {
		var id int64
		if _, err := fmt.Sscanf(q.Header.Get("Authorization"), "Bearer conv-%d", &id); err != nil {
			return conversations.Principal{}, err
		}
		return conversations.PrincipalOf(q.Context(), d, id)
	}}))
	t.Cleanup(r.srv.Close)
	return r
}

func (r *rig) exec(query string, args ...any) {
	r.t.Helper()
	if _, err := r.db.Exec(query, args...); err != nil {
		r.t.Fatal(err)
	}
}

func (r *rig) open(ctx context.Context, conversation int, provider, body string) (*http.Response, error) {
	r.t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, r.srv.URL+Path, strings.NewReader(body))
	if err != nil {
		r.t.Fatal(err)
	}
	req.Header.Set("Authorization", fmt.Sprintf("Bearer conv-%d", conversation))
	req.Header.Set(ProviderHeader, provider)
	return http.DefaultClient.Do(req)
}

func (r *rig) chat(conversation int, provider, body string) (int, string) {
	r.t.Helper()
	ctx, cancel := context.WithTimeout(r.t.Context(), soon)
	defer cancel()
	res, err := r.open(ctx, conversation, provider, body)
	if err != nil {
		r.t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		r.t.Fatal(err)
	}
	return res.StatusCode, string(data)
}

func (r *rig) refuses(what string, conversation int, provider, body string, want Failure) {
	r.t.Helper()
	before := r.computers.asked()
	status, said := r.chat(conversation, provider, body)
	var got refusal
	if json.Unmarshal([]byte(said), &got) != nil || status != 409 || got.Error.Code != want || !strings.HasPrefix(got.Error.Message, string(want)+": ") {
		r.t.Errorf("%s: %d %s, want %s", what, status, said, want)
	}
	if r.computers.asked() != before {
		r.t.Errorf("%s: the computer was asked", what)
	}
}

var own = providers.ComputerProvider(1, computer)

func TestTheOwnersChatAndRoutineAreAnswered(t *testing.T) {
	r := newRig(t)
	for _, conversation := range []int{mine, routine} {
		if status, body := r.chat(conversation, own, hello); status != 200 || body != "data: "+firstChunk+"\n\ndata: [DONE]\n\n" {
			t.Errorf("%d: %d %s", conversation, status, body)
		}
	}
}

func TestNobodyElseReachesTheModel(t *testing.T) {
	r := newRig(t)
	r.refuses("another person", others, own, hello, Refused)
	r.refuses("another person's own name for it", others, providers.ComputerProvider(2, computer), hello, Refused)
	r.refuses("one's own computer under another person's name", mine, providers.ComputerProvider(2, computer), hello, Refused)
	r.refuses("an app", fromApp, own, hello, Refused)
	r.refuses("a delegated child", fromChild, own, hello, Refused)
	r.refuses("a connected assistant", held, own, hello, Refused)
	r.refuses("a conversation that doesn't exist", 99, own, hello, Refused)
	for _, provider := range []string{"", "w1-_computer9", "u1-computer9", "u1-_computer09", "u1-_computer9/x", "http://192.0.2.1", "cli-claude"} {
		r.refuses("the provider "+provider, mine, provider, hello, Refused)
	}
	r.refuses("another computer", mine, providers.ComputerProvider(1, computer+1), hello, Refused)
	r.exec(`INSERT INTO conversation_members(conversation_id,user_id,role,added_by) VALUES(?,2,'participant',1)`, mineToo)
	r.refuses("a conversation with a participant", mineToo, own, hello, Refused)
}

func TestAProofOfWhatTheConversationWasIsRefused(t *testing.T) {
	r := newRig(t)
	was, err := conversations.PrincipalOf(t.Context(), r.db, mine)
	if err != nil {
		t.Fatal(err)
	}
	was.AgentConversation++
	stale := New(Options{DB: r.db, Policy: agentpolicy.New(r.db), Computers: r.computers, Authorize: func(*http.Request) (conversations.Principal, error) { return was, nil }})
	req := httptest.NewRequest(http.MethodPost, Path, strings.NewReader(hello))
	req.Header.Set(ProviderHeader, own)
	w := httptest.NewRecorder()
	if stale.ServeHTTP(w, req); w.Code != 409 || !strings.Contains(w.Body.String(), string(Refused)) || r.computers.asked() != 0 {
		t.Errorf("%d %s, %d calls", w.Code, w.Body, r.computers.asked())
	}
}

func TestARequestWithAnAddressOrAnythingUnknownIsRefused(t *testing.T) {
	r := newRig(t)
	for _, field := range []string{`"base_url":"http://192.0.2.1"`, `"address":"127.0.0.1:1"`, `"port":1`, `"anything":1`} {
		r.refuses(field, mine, own, strings.TrimSuffix(hello, "}")+","+field+"}", Failed)
	}
	r.refuses("too large", mine, own, `{"model":"qwen","messages":[{"role":"user","content":"`+strings.Repeat("a", int(nodemodels.ClientLimits.Request))+`"}]}`, TooLarge)
	for _, path := range []string{Path + "?address=127.0.0.1:1", Path + "/x", "/model"} {
		res, err := http.Post(r.srv.URL+path, "application/json", strings.NewReader(hello))
		if err != nil {
			t.Fatal(err)
		}
		_ = res.Body.Close()
		if res.StatusCode != 404 {
			t.Errorf("%s: %d", path, res.StatusCode)
		}
	}
}

func TestThePolicyOfTheWorkspaceIsAskedAtEachCall(t *testing.T) {
	r := newRig(t)
	r.exec(`INSERT INTO agent_policies(workspace_id,version,deny_personal_providers,updated_at) VALUES(1,1,1,'2026-01-01T00:00:00.000Z')`)
	r.refuses("personal providers off", mine, own, hello, Refused)
	r.exec(`UPDATE agent_policies SET deny_personal_providers=0, allowed_models='["u1-_computer9/other"]'`)
	r.refuses("a model outside the list", mine, own, hello, Refused)
	r.exec(`UPDATE agent_policies SET allowed_models='["u1-_computer9/qwen"]'`)
	if status, _ := r.chat(mine, own, hello); status != 200 {
		t.Errorf("a listed model: %d", status)
	}
	broken := New(Options{DB: r.db, Policy: brokenPolicy{}, Computers: r.computers, Authorize: func(*http.Request) (conversations.Principal, error) {
		return conversations.PrincipalOf(t.Context(), r.db, mine)
	}})
	req := httptest.NewRequest(http.MethodPost, Path, strings.NewReader(hello))
	req.Header.Set(ProviderHeader, own)
	w := httptest.NewRecorder()
	if broken.ServeHTTP(w, req); w.Code != 409 || !strings.Contains(w.Body.String(), string(Failed)) {
		t.Errorf("a policy that can't be read: %d %s", w.Code, w.Body)
	}
}

type brokenPolicy struct{ agentpolicy.Admitter }

func (brokenPolicy) Admit(context.Context, agentpolicy.Request) (agentpolicy.Decision, error) {
	return agentpolicy.Decision{}, errors.New("disk")
}

func (r *rig) hangs() (left <-chan struct{}) {
	gone := make(chan struct{}, 1)
	r.computers.set(func() {
		r.computers.chat = func(ctx context.Context, event func([]byte) error) error {
			if err := event([]byte(firstChunk)); err != nil {
				return err
			}
			<-ctx.Done()
			gone <- struct{}{}
			return ctx.Err()
		}
	})
	return gone
}

func (r *rig) wasLeft(left <-chan struct{}) {
	r.t.Helper()
	select {
	case <-left:
	case <-time.After(soon):
		r.t.Fatal("the computer still answers")
	}
}

func TestACallEndsWhenItsAccessDoes(t *testing.T) {
	for name, end := range map[string]func(r *rig){
		"the computer is unpaired": func(r *rig) { r.computers.set(func() { r.computers.err = nodes.ErrModelRefused }) },
		"the switch is another":    func(r *rig) { r.computers.set(func() { r.computers.id = 2 }) },
		"the policy changed": func(r *rig) {
			r.exec(`INSERT INTO agent_policies(workspace_id,version,deny_personal_providers,updated_at) VALUES(1,1,1,'2026-01-01T00:00:00.000Z')`)
		},
		"the person left the workspace": func(r *rig) { r.exec(`DELETE FROM memberships WHERE user_id=1`) },
		"the account is disabled":       func(r *rig) { r.exec(`UPDATE users SET disabled_at='2026-01-01T00:00:00Z' WHERE id=1`) },
		"a participant joined": func(r *rig) {
			r.exec(`INSERT INTO conversation_members(conversation_id,user_id,role,added_by) VALUES(?,2,'participant',1)`, mine)
		},
		"the conversation is archived": func(r *rig) { r.exec(`UPDATE conversations SET archived_at='2026-01-01T00:00:00Z' WHERE id=?`, mine) },
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			left := r.hangs()
			res, err := r.open(t.Context(), mine, own, hello)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = res.Body.Close() }()
			first := make([]byte, len("data: "+firstChunk+"\n\n"))
			if _, err := io.ReadFull(res.Body, first); err != nil {
				t.Fatal(err)
			}
			end(r)
			rest, err := io.ReadAll(res.Body)
			if err != nil || !strings.Contains(string(rest), string(Refused)) || strings.Contains(string(rest), "[DONE]") {
				t.Errorf("%q %v", rest, err)
			}
			r.wasLeft(left)
		})
	}
}

func TestCancellingEndsTheComputersCall(t *testing.T) {
	r := newRig(t)
	left := r.hangs()
	ctx, cancel := context.WithCancel(t.Context())
	res, err := r.open(ctx, mine, own, hello)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	_ = res.Body.Close()
	r.wasLeft(left)
}

func TestACutReplyNeverLooksComplete(t *testing.T) {
	r := newRig(t)
	for _, tc := range []struct {
		err  error
		want Failure
	}{{nodemodels.ErrCut, Cut}, {nodemodels.ErrBadNode, Failed}, {nodemodels.ErrOffline, Offline}} {
		r.computers.set(func() {
			r.computers.chat = func(_ context.Context, event func([]byte) error) error {
				_ = event([]byte(firstChunk))
				return tc.err
			}
		})
		status, body := r.chat(mine, own, hello)
		if status != 200 || strings.Contains(body, "[DONE]") || !strings.Contains(body, `"code":"`+string(tc.want)+`"`) {
			t.Errorf("%v: %d %s", tc.err, status, body)
		}
	}
}

func TestOneComputerAnswersAFewCallsAtOnce(t *testing.T) {
	r := newRig(t)
	left := r.hangs()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	for range callsPerComputer {
		res, err := r.open(ctx, mine, own, hello)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
	}
	r.refuses("one more", mine, own, hello, Busy)
	cancel()
	for range callsPerComputer {
		r.wasLeft(left)
	}
	r.computers.set(func() { r.computers.chat = func(context.Context, func([]byte) error) error { return nil } })
	for deadline := time.Now().Add(soon); ; time.Sleep(5 * time.Millisecond) {
		if status, _ := r.chat(mine, own, hello); status == 200 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the places never came back")
		}
	}
}

func TestEachFailureIsKnownToTheConversations(t *testing.T) {
	for _, f := range Failures() {
		if said[f] == "" || conversations.FailureCode(f.message()) != string(f) {
			t.Errorf("%s is read as %q", f, conversations.FailureCode(f.message()))
		}
	}
	if len(said) != len(Failures()) {
		t.Errorf("%d texts for %d failures", len(said), len(Failures()))
	}
}
