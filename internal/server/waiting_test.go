package server

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/cliaccounts"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/notifications"
	"taskto.ai/taskto/internal/routines"
	"taskto.ai/taskto/internal/serverkey"
	"taskto.ai/taskto/internal/toolapproval"
	"taskto.ai/taskto/internal/waiting"
)

type needsYouStack struct {
	*waitingStack
	notifier *notifications.Service
	list     *waiting.Service
}

func newNeedsYouStack(t *testing.T) *needsYouStack {
	t.Helper()
	w := &needsYouStack{waitingStack: &waitingStack{approvalStack: &approvalStack{now: time.Now()}, agent: 40_000}}
	w.stack = newStackDB(t, func(o *Options, sqlDB *sql.DB) {
		defer func() { w.list = waiting.New(waitingSources(*o)...) }()
		w.store = toolapproval.NewStore(sqlDB, func() time.Time { return w.now })
		accounts := cliaccounts.New(sqlDB, cliaccounts.Off, nil)
		accounts.SetToolApprovals(w.store)
		w.worker = &workerPrompts{Service: accounts, waiting: map[int64][]cliworker.PermissionRequest{}, failing: map[int64]bool{}, partial: map[int64]bool{}}
		o.Conversations = conversations.New(sqlDB, nil)
		o.Conversations.SetCLIQuestions(w.worker)
		key, err := serverkey.Load(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		if w.notifier, err = notifications.New(t.Context(), sqlDB, access.New(sqlDB, nil), notifications.Options{Key: key}); err != nil {
			t.Fatal(err)
		}
		o.Notifications = w.notifier
		o.Routines = routines.New(sqlDB)
		o.Routines.SetPolicy(agentpolicy.New(sqlDB))
		o.Routines.SetLoginCheck(cliaccounts.RoutineLogin)
		o.Tools = agenttools.New(agenttools.Options{DB: sqlDB, Routines: o.Routines, Policy: agentpolicy.New(sqlDB)})
		o.Tools.SetConversations(o.Conversations)
		if err := o.Routines.Enable(o.Scheduler); err != nil {
			t.Fatal(err)
		}
	})
	return w
}

func (w *needsYouStack) chat(ws, owner int64, title string) int64 {
	w.t.Helper()
	w.agent++
	return w.conversation(ws, owner, w.agent, title)
}

func (w *needsYouStack) running(owner, conversation int64) {
	w.t.Helper()
	w.t.Cleanup(w.notifier.WatchPermissions(owner, conversation))
}

func (w *needsYouStack) waitingPath(ws int64) string {
	return fmt.Sprintf("/api/workspaces/%d/waiting", ws)
}

func (w *needsYouStack) needs(who person, ws int64) waiting.List {
	w.t.Helper()
	rec := w.request(http.MethodGet, w.waitingPath(ws), nil, sameOrigin(who.cookie))
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		w.t.Fatalf("waiting = %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), promptMarker) {
		w.t.Fatalf("the reply holds a command, a path or a message: %s", rec.Body)
	}
	var out waiting.List
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil || out.Items == nil || out.Unread == nil {
		w.t.Fatalf("%v: %s", err, rec.Body)
	}
	return out
}

func (w *needsYouStack) kinds(who person, ws int64) []string {
	w.t.Helper()
	out := []string{}
	for _, item := range w.needs(who, ws).Items {
		out = append(out, item.Kind)
	}
	slices.Sort(out)
	return out
}

func (w *needsYouStack) member(conversation, user int64, role string) {
	w.exec(`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, ?)`, conversation, user, role)
}

func (w *needsYouStack) handOver(conversation int64, since time.Time) {
	w.exec(`INSERT INTO conversation_run_notices (conversation_id, run_id, handled_at, ended_at, ran_ms, own, handed_over, goes_on, waiting_since)
		VALUES (?1, 5, ?2, ?2, 1, 1, 3, 0, ?2)`, conversation, since.UnixMilli())
}

func (w *needsYouStack) childAsks(ws, owner, parent int64, since time.Time) {
	w.exec(`INSERT INTO conversation_delegations (parent_id, closed) VALUES (?, 1)`, parent)
	child := w.scalar(`INSERT INTO conversation_children (parent_id, owner_id, workspace_id, parent_agent, request_key, fingerprint, space_id, generation, folder,
			title, prompt, provider, model, effort, state, delegation, waiting, question, asked_at)
		SELECT id, owner_id, workspace_id, agent_id, ?1, x'00', 1, 1, '', ?2, ?2, 'p', 'm', '', 'running', (SELECT max(id) FROM conversation_delegations), 1, ?2, ?3
		FROM conversations WHERE id = ?4 RETURNING id`, fmt.Sprintf("%d", w.agent), promptMarker, since.UnixMilli(), parent)
	w.agent++
	w.exec(`INSERT INTO conversations (workspace_id, owner_id, agent_id, title, origin, origin_kind) VALUES (?, ?, ?, ?, ?, 'child')`,
		ws, owner, w.agent, promptMarker, fmt.Sprintf("child:%d", child))
}

func (w *needsYouStack) routineToAccept(ws int64, who person) int64 {
	w.t.Helper()
	w.exec("INSERT INTO cli_accounts (user_id,cli,slot,state,auth_method) VALUES (?,'claude',1,'connected','claude.ai')", who.id)
	body := routineBody("Weekly summary")
	body["prompt"] = promptMarker
	body["model"] = map[string]any{"provider": "cli-claude", "model_id": "default", "account": fmt.Sprintf("claude.%d", w.scalar("SELECT generation FROM cli_accounts WHERE user_id=?", who.id))}
	code, made := w.browser(who.cookie, http.MethodPost, w.routinesPath(ws, ""), body)
	if code != http.StatusCreated {
		w.t.Fatalf("routine = %d %v", code, made)
	}
	return id(made["id"])
}

func (w *needsYouStack) assistantAsks(ws int64, who person) int64 {
	w.t.Helper()
	code, made := w.browser(who.cookie, http.MethodPost, fmt.Sprintf("/api/workspaces/%d/tokens", ws), map[string]any{"name": "assistant", "assistant": map[string]any{"open": "ask"}})
	if code != http.StatusCreated {
		w.t.Fatalf("token = %d %v", code, made)
	}
	w.exec(`INSERT INTO assistant_starts (token_id, revision, state, request)
		SELECT id, scope_revision, 'pending', ?1 FROM access_tokens WHERE id = (SELECT max(id) FROM access_tokens WHERE user_id = ?2)`,
		fmt.Sprintf(`{"content":%q}`, promptMarker), who.id)
	return w.scalar(`SELECT max(id) FROM assistant_starts`)
}

func (w *needsYouStack) oneOfEach(ws int64, who person, reader int64) map[string]int64 {
	w.t.Helper()
	asks, delegates := w.chat(ws, who.id, "Quarterly report"), w.chat(ws, who.id, "Price comparison")
	suggested, browser := w.chat(ws, who.id, "Translate the guide"), w.chat(ws, who.id, "Supplier research")
	w.ask(ws, who.id, asks, promptMarker)
	w.childAsks(ws, who.id, delegates, w.now.Add(-3*time.Hour))
	w.handOver(browser, w.now.Add(-time.Hour))
	w.member(suggested, reader, "viewer")
	w.exec(`INSERT INTO conversation_suggestions (conversation_id, author_id, content, created_at) VALUES (?, ?, ?, ?)`, suggested, reader, promptMarker, w.now.Add(-2*time.Hour).UnixMilli())
	routine := w.routineToAccept(ws, who)
	return map[string]int64{
		waiting.KindPermission: asks, waiting.KindChildQuestion: delegates, waiting.KindSuggestion: suggested, waiting.KindBrowser: browser,
		waiting.KindRoutineAcceptance: routine, waiting.KindAssistantRequest: w.assistantAsks(ws, who),
	}
}

func TestWhatWaitsHasARowOfEachKindWithItsTitleTimesAndTarget(t *testing.T) {
	w := newNeedsYouStack(t)
	made := w.oneOfEach(w.one, w.bob, w.carol.id)
	got := w.needs(w.bob, w.one)
	if len(got.Unread) != 0 {
		t.Fatalf("unread %+v", got.Unread)
	}
	want := []struct {
		kind, title, target string
		expires             bool
	}{
		{waiting.KindPermission, "Quarterly report", "%d", true},
		{waiting.KindAssistantRequest, "assistant", "", true},
		{waiting.KindChildQuestion, "Price comparison", "%d", false},
		{waiting.KindSuggestion, "Translate the guide", "%d", false},
		{waiting.KindBrowser, "Supplier research", "%d", false},
		{waiting.KindRoutineAcceptance, "Weekly summary", "routines:%d", false},
	}
	if len(got.Items) != len(want) {
		t.Fatalf("items %+v", got.Items)
	}
	for i, item := range got.Items {
		section, target := "conversations", want[i].target
		if target == "" {
			section = "notifications"
		} else {
			target = fmt.Sprintf(target, made[want[i].kind])
		}
		if item.Kind != want[i].kind || item.Title != want[i].title || item.Count != 1 || item.Since == nil || (item.Until != nil) != want[i].expires ||
			item.Target != (waiting.Target{Section: section, Item: target}) || item.ID != fmt.Sprintf("%s:%d", item.Kind, made[item.Kind]) {
			t.Errorf("item %d = %+v, want %+v", i, item, want[i])
		}
	}
}

func TestWhatWaitsIsOnlyTheCallersOwnInABrowserSession(t *testing.T) {
	w := newNeedsYouStack(t)
	w.oneOfEach(w.one, w.bob, w.carol.id)
	if got := w.needs(w.carol, w.one); len(got.Items)+len(got.Unread) != 0 {
		t.Fatalf("a viewer was told %+v", got)
	}
	if got := w.needs(w.alice, w.one); len(got.Items)+len(got.Unread) != 0 {
		t.Fatalf("an admin was told %+v", got)
	}
	w.workspaceTwoTeam(w.bob)
	if got := w.needs(w.bob, w.two); len(got.Items)+len(got.Unread) != 0 {
		t.Fatalf("another workspace's list has %+v", got)
	}
	token, _ := w.newToken(w.bob.cookie, w.one, "agent")
	if code, reply := w.api(token, http.MethodGet, w.waitingPath(w.one), nil); code != http.StatusForbidden || reply["code"] != "token_refused" {
		t.Fatalf("an access token got %d %v", code, reply)
	}
}

func TestWhatWaitsIsGoneWithTheCallersAccess(t *testing.T) {
	for name, tc := range map[string]struct {
		code string
		end  func(w *needsYouStack)
	}{
		"suspended": {"workspace_suspended", func(w *needsYouStack) { w.requestWorkspaceDeletion() }},
		"removed": {"workspace_not_found", func(w *needsYouStack) {
			w.exec(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, w.two, w.bob.id)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newNeedsYouStack(t)
			w.workspaceTwoTeam(w.bob, w.carol)
			w.oneOfEach(w.two, w.bob, w.carol.id)
			if got := w.needs(w.bob, w.two); len(got.Items) != 6 {
				t.Fatalf("before: %+v", got)
			}
			tc.end(w)
			if code, reply := w.browser(w.bob.cookie, http.MethodGet, w.waitingPath(w.two), nil); code < 400 || reply["code"] != tc.code {
				t.Errorf("the route answers %d %v", code, reply)
			}
			if got, err := w.list.List(t.Context(), w.two, w.bob.id); err != nil || len(got.Items)+len(got.Unread) != 0 {
				t.Errorf("each read on its own still gives %+v, %v", got, err)
			}
		})
	}
}

func TestAChatTakenAwayWhileItsQuestionsAreReadIsLeftOut(t *testing.T) {
	w := newNeedsYouStack(t)
	chat := w.chat(w.one, w.bob.id, "Quarterly report")
	w.running(w.bob.id, chat)
	w.prompt(chat, "q", time.Minute)
	if got := w.kinds(w.bob, w.one); !slices.Equal(got, []string{waiting.KindPermission}) {
		t.Fatalf("before: %v", got)
	}
	w.worker.onAsk = func(id int64) { w.exec(`UPDATE conversations SET trashed_at = 1 WHERE id = ?`, id) }
	if got := w.needs(w.bob, w.one); len(got.Items)+len(got.Unread) != 0 {
		t.Fatalf("after: %+v", got)
	}
}

func TestQuestionsOfAChatMakeOneRowWithTheOldestTimeAndTheFirstExpiry(t *testing.T) {
	w := newNeedsYouStack(t)
	chat, expired := w.chat(w.one, w.bob.id, "Quarterly report"), w.chat(w.one, w.bob.id, "Too late")
	w.running(w.bob.id, chat)
	w.running(w.bob.id, expired)
	soon, later, past := w.now.Add(time.Minute), w.now.Add(time.Hour), w.now.Add(-time.Second)
	for id, until := range map[string]*time.Time{"a": &later, "b": nil, "c": &soon, "d": &past} {
		w.waiting(chat, cliworker.PermissionRequest{ID: id, Tool: promptMarker, Input: promptMarker, AskedAt: w.now.Add(-5 * time.Minute), ExpiresAt: until})
	}
	w.waiting(expired, cliworker.PermissionRequest{ID: "e", AskedAt: w.now.Add(-time.Hour), ExpiresAt: &past})
	got := w.needs(w.bob, w.one)
	if len(got.Items) != 1 || len(got.Unread) != 0 {
		t.Fatalf("got %+v", got)
	}
	item := got.Items[0]
	if item.Title != "Quarterly report" || item.Count != 3 || !item.Since.Equal(w.now.Add(-5*time.Minute)) || item.Until == nil || !item.Until.Equal(soon) {
		t.Fatalf("item %+v", item)
	}
}

func TestAWaitingChatOlderThanTheNewestHundredIsListed(t *testing.T) {
	w := newNeedsYouStack(t)
	old := w.chat(w.one, w.bob.id, "The oldest")
	w.exec(`UPDATE conversations SET updated_at = '2020-01-01T00:00:00.000Z' WHERE id = ?`, old)
	w.running(w.bob.id, old)
	w.prompt(old, "q", time.Minute)
	w.exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 120)
		INSERT INTO conversations (workspace_id, owner_id, agent_id, title) SELECT ?, ?, 90000 + i, 'newer' FROM n`, w.one, w.bob.id)
	if got := w.needs(w.bob, w.one); len(got.Items) != 1 || got.Items[0].Title != "The oldest" {
		t.Fatalf("got %+v", got)
	}
}

func TestAChatOnAComputerThatDoesNotAnswerIsSaidToBeUnread(t *testing.T) {
	w := newNeedsYouStack(t)
	offline, other := w.chat(w.one, w.bob.id, "On my laptop"), w.chat(w.one, w.bob.id, "Quarterly report")
	w.exec("INSERT INTO nodes (user_id,identity,credential_hash,name,os,version,address,phrase,expires_at,confirmed_at) SELECT id,cli_identity,randomblob(16),'laptop','linux','1','a','p',9999999999999,1 FROM users WHERE id=?", w.bob.id)
	w.exec("INSERT INTO node_workspaces (node_id,workspace_id,user_id) SELECT id,?,user_id FROM nodes", w.one)
	w.exec("INSERT INTO cli_accounts (user_id,cli,slot,state,auth_method,node_id) SELECT user_id,'claude',1,'connected','claude.ai',id FROM nodes")
	w.exec(`INSERT INTO node_turns (execution, turn_id, node_id, user_id, workspace_id, conversation_id, account_id, generation, cli, slot, started_at, deadline_at, tools_nonce)
		SELECT 't', 't', node_id, user_id, ?, ?, id, generation, cli, slot, ?, ?, 'nonce-nonce-nonce-nonce' FROM cli_accounts`,
		w.one, offline, w.now.UnixMilli(), w.now.Add(30*time.Minute).UnixMilli())
	w.worker.partial[offline] = true
	w.running(w.bob.id, other)
	w.worker.failing[other] = true
	got := w.needs(w.bob, w.one)
	if len(got.Items) != 0 || len(got.Unread) != 2 {
		t.Fatalf("got %+v", got)
	}
	for i, want := range []waiting.Unread{{Title: "On my laptop", Computer: "laptop"}, {Title: "Quarterly report"}} {
		u, chat := got.Unread[i], []int64{offline, other}[i]
		if u.Kind != waiting.KindPermission || u.Title != want.Title || u.Computer != want.Computer || u.Target == nil || *u.Target != waiting.Chat(chat) {
			t.Errorf("unread %d = %+v, want %+v", i, u, want)
		}
	}
	if got := w.needs(w.carol, w.one); len(got.Unread) != 0 {
		t.Fatalf("another member was told %+v", got.Unread)
	}
}

func TestWhatIsSettledLeavesTheList(t *testing.T) {
	w := newNeedsYouStack(t)
	made := w.oneOfEach(w.one, w.bob, w.carol.id)
	for kind, query := range map[string]string{
		waiting.KindPermission:        `DELETE FROM agent_tool_approvals WHERE conversation_id = ?`,
		waiting.KindChildQuestion:     `UPDATE conversation_children SET waiting = 0, question = '' WHERE parent_id = ?`,
		waiting.KindSuggestion:        `DELETE FROM conversation_suggestions WHERE conversation_id = ?`,
		waiting.KindBrowser:           `UPDATE conversation_run_notices SET closed_at = 1 WHERE conversation_id = ?`,
		waiting.KindRoutineAcceptance: `UPDATE routines SET accepted_at = updated_at, accepted_by = owner_id, accepted_login = 0 WHERE id = ?`,
		waiting.KindAssistantRequest:  `UPDATE assistant_starts SET expires_at = '2000-01-01T00:00:00.000Z' WHERE id = ?`,
	} {
		if !slices.Contains(w.kinds(w.bob, w.one), kind) {
			t.Fatalf("%s isn't listed", kind)
		}
		w.exec(query, made[kind])
		if slices.Contains(w.kinds(w.bob, w.one), kind) {
			t.Errorf("%s is still listed", kind)
		}
	}
}

func TestARequestAboutARoutineThatChangedSinceIsNotListed(t *testing.T) {
	w := newNeedsYouStack(t)
	code, made := w.browser(w.bob.cookie, http.MethodPost, fmt.Sprintf("/api/workspaces/%d/tokens", w.one), map[string]any{"name": "planner", "assistant": map[string]any{"open": "ask", "routines": true}})
	if code != http.StatusCreated {
		t.Fatal(code, made)
	}
	raw := made["token"].(string)
	proposed := w.toolOK(raw, "propose_routine", map[string]any{"notify": "always", "title": "Weekly", "prompt": promptMarker, "calendar": map[string]any{"at": "08:00", "time_zone": "UTC"}})["routine"].(map[string]any)
	w.toolOK(raw, "activate_routine", map[string]any{"routine_id": id(proposed["id"])})
	if got := w.needs(w.bob, w.one); len(got.Items) != 1 || got.Items[0].Kind != waiting.KindAssistantRequest || got.Items[0].Title != "planner" {
		t.Fatalf("asked: %+v", got)
	}
	w.toolOK(raw, "update_routine", map[string]any{"routine_id": id(proposed["id"]), "prompt": "another"})
	if got := w.needs(w.bob, w.one); len(got.Items) != 0 {
		t.Fatalf("changed since: %+v", got)
	}
}

func TestAccessLostWhileTheListIsReadEndsTheReply(t *testing.T) {
	w := newNeedsYouStack(t)
	w.workspaceTwoTeam(w.bob, w.carol)
	w.oneOfEach(w.two, w.bob, w.carol.id)
	w.worker.onAsk = func(int64) {
		w.exec(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, w.two, w.bob.id)
	}
	if code, reply := w.browser(w.bob.cookie, http.MethodGet, w.waitingPath(w.two), nil); code != http.StatusNotFound || reply["items"] != nil {
		t.Fatalf("got %d %v", code, reply)
	}
}

func TestARequestEndsWithItsTokenWhenThatIsSooner(t *testing.T) {
	w := newNeedsYouStack(t)
	w.assistantAsks(w.one, w.bob)
	until := func() time.Time {
		t.Helper()
		got := w.needs(w.bob, w.one)
		if len(got.Items) != 1 || got.Items[0].Until == nil || got.Items[0].Since == nil || time.Since(*got.Items[0].Since).Abs() > time.Minute {
			t.Fatalf("got %+v", got)
		}
		return *got.Items[0].Until
	}
	about := func(want time.Duration) bool { return (time.Until(until()) - want).Abs() < time.Minute }
	if !about(24 * time.Hour) {
		t.Fatalf("its own life: %s", until())
	}
	w.notifier.SetTokenCap(func() time.Duration { return 2 * time.Hour })
	if !about(2 * time.Hour) {
		t.Fatalf("the cap on a token's age: %s", until())
	}
	w.exec(`UPDATE access_tokens SET expires_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now', '+1 hour') WHERE id = (SELECT max(id) FROM access_tokens)`)
	if !about(time.Hour) {
		t.Fatalf("the token's end: %s", until())
	}
}

func (w *needsYouStack) routineRuns(ws int64, who person) (chat, run int64) {
	w.t.Helper()
	routine := w.routineToAccept(ws, who)
	w.exec(`UPDATE routines SET accepted_at = updated_at, accepted_by = owner_id, accepted_login = 1 WHERE id = ?`, routine)
	w.agent++
	chat = w.scalar(`INSERT INTO conversations (workspace_id, owner_id, agent_id, title, origin, origin_kind, origin_routine_id)
		VALUES (?, ?, ?, ?, 'routine-run:1', 'routine', ?) RETURNING id`, ws, who.id, w.agent, promptMarker, routine)
	run = w.scalar(`INSERT INTO routine_runs (routine_id, occurrence, state, conversation_id) VALUES (?, 'o', 'running', ?) RETURNING id`, routine, chat)
	w.running(who.id, chat)
	return chat, run
}

func TestARoutineThatAsksIsListedByItsNameUntilItIsAnswered(t *testing.T) {
	w := newNeedsYouStack(t)
	chat, run := w.routineRuns(w.one, w.bob)
	if got := w.needs(w.bob, w.one); len(got.Items)+len(got.Unread) != 0 {
		t.Fatalf("before it asks: %+v", got)
	}
	w.waiting(chat, cliworker.PermissionRequest{ID: "q", Tool: promptMarker, Input: promptMarker, AskedAt: w.now.Add(-time.Minute)})
	until := w.now.Add(40 * time.Minute).UTC().Truncate(time.Millisecond)
	w.exec(`UPDATE routine_runs SET wait_reason = 'approval', wait_until = ? WHERE id = ?`, until.Format("2006-01-02T15:04:05.000Z"), run)
	got := w.needs(w.bob, w.one)
	if len(got.Items) != 1 || len(got.Unread) != 0 {
		t.Fatalf("asks: %+v", got)
	}
	item := got.Items[0]
	if item.Kind != waiting.KindRoutinePermission || item.Title != "Weekly summary" || item.Target != waiting.Chat(chat) || item.Until == nil || !item.Until.Equal(until) {
		t.Fatalf("item %+v", item)
	}
	if got := w.needs(w.carol, w.one); len(got.Items)+len(got.Unread) != 0 {
		t.Fatalf("another member was told %+v", got)
	}
	w.worker.failing[chat] = true
	if got := w.needs(w.bob, w.one); len(got.Items) != 0 || len(got.Unread) != 1 || got.Unread[0].Kind != waiting.KindRoutinePermission || got.Unread[0].Title != "Weekly summary" {
		t.Fatalf("not read: %+v", got)
	}
	w.worker.failing[chat] = false
	w.worker.waiting[chat] = nil
	if got := w.needs(w.bob, w.one); len(got.Items)+len(got.Unread) != 0 {
		t.Fatalf("answered: %+v", got)
	}
}
