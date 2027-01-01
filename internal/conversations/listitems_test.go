package conversations

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
)

type askedQuestions struct {
	hang   bool
	slow   map[int64]bool
	onAsk  func()
	mu     sync.Mutex
	waits  map[int64]int
	asked  []int64
	asking []int64

	running    []int64
	runningErr error
}

func (a *askedQuestions) RunningChats(context.Context, int64) ([]int64, error) {
	return a.running, a.runningErr
}

func (a *askedQuestions) Questions(ctx context.Context, user, conv int64) ([]cliworker.PermissionRequest, error) {
	if a.onAsk != nil {
		a.onAsk()
	}
	if a.hang || a.slow[conv] {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.asked = append(a.asked, conv)
	a.asking = append(a.asking, user)
	out := make([]cliworker.PermissionRequest, a.waits[conv])
	for i := range out {
		out[i] = cliworker.PermissionRequest{ID: fmt.Sprintf("q%d", i), Tool: "Bash"}
	}
	return out, nil
}

func (a *askedQuestions) QuestionsRead(ctx context.Context, user, conv int64) ([]cliworker.PermissionRequest, bool, error) {
	asked, err := a.Questions(ctx, user, conv)
	return asked, err == nil, err
}

func (a *askedQuestions) Answer(context.Context, int64, int64, string, bool) error {
	return cliworker.ErrNoPermission
}

func (a *askedQuestions) askedFor() []int64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]int64(nil), a.asked...)
}

func (e *env) agentID(conv int64) int64 {
	e.t.Helper()
	var id int64
	if err := e.db.QueryRow(`SELECT agent_id FROM conversations WHERE id = ?`, conv).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	return id
}

func itemsOf(t *testing.T, c *client, ws int64, query string) map[int64]ConversationListItem {
	t.Helper()
	list := decode[struct {
		Conversations []ConversationListItem `json:"conversations"`
	}](t, c.expect(http.StatusOK, http.MethodGet, path(ws, query), nil)).Conversations
	out := map[int64]ConversationListItem{}
	for _, item := range list {
		out[item.ID] = item
	}
	return out
}

func TestListReportsRunningPendingQuestionsAndTheModel(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	waiting := owner.create(ws, nil)
	running := owner.create(ws, nil)
	idle := owner.create(ws, nil)
	bare := owner.create(ws, nil)
	e.rt.busy = map[int64]bool{e.agentID(waiting.ID): true, e.agentID(running.ID): true}
	e.rt.noModel = map[int64]bool{e.agentID(bare.ID): true}
	asked := &askedQuestions{waits: map[int64]int{waiting.ID: 2, running.ID: 0, idle.ID: 3}}
	e.svc.SetCLIQuestions(asked)

	got := itemsOf(t, owner, ws, "")
	if len(got) != 4 {
		t.Fatalf("list = %+v", got)
	}
	if w := got[waiting.ID]; !w.Running || w.PendingQuestions != 2 || w.Model == nil || w.Model.Provider != "script" || w.Model.ModelID != "script-1" {
		t.Fatalf("a conversation with questions = %+v", w)
	}
	if r := got[running.ID]; !r.Running || r.PendingQuestions != 0 {
		t.Fatalf("a running conversation = %+v", r)
	}
	if i := got[idle.ID]; i.Running || i.PendingQuestions != 0 || i.Model == nil {
		t.Fatalf("an idle conversation = %+v", i)
	}
	for id, item := range got {
		if item.StateUnknown {
			t.Fatalf("a row the runtime answered for is unknown: %d %+v", id, item)
		}
	}
	if b := got[bare.ID]; b.Model != nil || b.Running {
		t.Fatalf("a conversation with no model = %+v", b)
	}
	for _, id := range asked.askedFor() {
		if id == idle.ID || id == bare.ID {
			t.Fatalf("questions asked for a conversation with no turn: %v", asked.askedFor())
		}
	}
}

func TestAViewerOfASharedConversationSeesNoPendingQuestions(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	reader := e.invite(owner, ws, "reader@example.com")
	conv := owner.create(ws, nil)
	owner.expect(http.StatusOK, http.MethodPut, path(ws, fmt.Sprintf("/%d/members/%d", conv.ID, reader.id)), map[string]any{"role": "viewer"})
	e.rt.busy = map[int64]bool{e.agentID(conv.ID): true}
	asked := &askedQuestions{waits: map[int64]int{conv.ID: 2}}
	e.svc.SetCLIQuestions(asked)

	mine := itemsOf(t, owner, ws, "")[conv.ID]
	if mine.PendingQuestions != 2 {
		t.Fatalf("the owner's own row = %+v", mine)
	}
	asked.mu.Lock()
	asked.asked, asked.asking = nil, nil
	asked.mu.Unlock()

	theirs := itemsOf(t, reader, ws, "?shared=true")[conv.ID]
	if theirs.ID == 0 || theirs.Role != RoleViewer {
		t.Fatalf("the viewer's list = %+v", theirs)
	}
	if theirs.PendingQuestions != 0 || !theirs.Running {
		t.Fatalf("a viewer's row = %+v", theirs)
	}
	if got := asked.askedFor(); len(got) != 0 {
		t.Fatalf("questions asked for a viewer's row: %v", got)
	}
}

func TestListSurvivesARuntimeThatFailsOrHangs(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	conv := owner.create(ws, nil)
	e.rt.busy = map[int64]bool{e.agentID(conv.ID): true}
	e.svc.SetCLIQuestions(&askedQuestions{waits: map[int64]int{conv.ID: 1}})

	e.rt.busyErr = fmt.Errorf("the runtime is down")
	if got := itemsOf(t, owner, ws, "")[conv.ID]; got.Running || got.PendingQuestions != 0 || !got.StateUnknown {
		t.Fatalf("with the runtime failing: %+v", got)
	}
	e.rt.busyErr = nil
	e.rt.err = fmt.Errorf("the model read failed")
	if got := itemsOf(t, owner, ws, "")[conv.ID]; got.ID != conv.ID || got.Model != nil {
		t.Fatalf("with the model read failing: %+v", got)
	}
	e.rt.err = nil

	e.rt.busyErr = nil
	e.rt.hangBusy = true
	e.svc.listWait = 100 * time.Millisecond
	start := time.Now()
	got := itemsOf(t, owner, ws, "")[conv.ID]
	if got.ID != conv.ID || got.Running || got.PendingQuestions != 0 || !got.StateUnknown {
		t.Fatalf("with the runtime hanging: %+v", got)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("the list waited %v for a hanging runtime", time.Since(start))
	}
}

func TestListWorksWithTheAgentOff(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	conv := owner.create(ws, nil)
	e.svc.agent = nil
	got := itemsOf(t, owner, ws, "")[conv.ID]
	if got.ID != conv.ID || got.Running || got.PendingQuestions != 0 || got.Model != nil || got.StateUnknown {
		t.Fatalf("with the agent off: %+v", got)
	}
}

func TestArchivedListMakesNoRuntimeCall(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	conv := owner.create(ws, nil)
	owner.expect(http.StatusOK, http.MethodPatch, path(ws, fmt.Sprintf("/%d", conv.ID)), map[string]any{"archived": true})
	e.rt.busy = map[int64]bool{e.agentID(conv.ID): true}
	before := e.rt.busyCalls.Load()
	got := itemsOf(t, owner, ws, "?archived=true")[conv.ID]
	if got.ID != conv.ID || got.Running || got.Model != nil || got.StateUnknown {
		t.Fatalf("an archived row = %+v", got)
	}
	if n := e.rt.busyCalls.Load(); n != before {
		t.Fatalf("the archived list called the runtime %d times", n-before)
	}
}

func TestListEnrichesOnlyRowsOfTheCallersOwnList(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	other := e.invite(owner, ws, "other@example.com")
	mine := owner.create(ws, nil)
	theirs := other.create(ws, nil)
	e.rt.busy = map[int64]bool{e.agentID(mine.ID): true, e.agentID(theirs.ID): true}
	asked := &askedQuestions{waits: map[int64]int{mine.ID: 1, theirs.ID: 4}}
	e.svc.SetCLIQuestions(asked)

	got := itemsOf(t, owner, ws, "")
	if len(got) != 1 || got[mine.ID].PendingQuestions != 1 {
		t.Fatalf("the owner's list = %+v", got)
	}
	if ids := asked.askedFor(); len(ids) != 1 || ids[0] != mine.ID {
		t.Fatalf("questions asked for %v, want only %d", ids, mine.ID)
	}
	if o := itemsOf(t, other, ws, ""); len(o) != 1 || o[theirs.ID].PendingQuestions != 4 {
		t.Fatalf("the other person's list = %+v", o)
	}
}

func TestListReadsOfAHangingQuestionSourceEndWithTheReply(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	conv := owner.create(ws, nil)
	e.rt.busy = map[int64]bool{e.agentID(conv.ID): true}
	asked := &askedQuestions{hang: true}
	e.svc.SetCLIQuestions(asked)
	e.svc.listWait = 100 * time.Millisecond
	got := itemsOf(t, owner, ws, "")[conv.ID]
	if got.ID != conv.ID || !got.Running || got.PendingQuestions != 0 || !got.StateUnknown {
		t.Fatalf("with the questions source hanging: %+v", got)
	}
}

func TestListRunsAtMostEightRowReadsAtOnce(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	for range 20 {
		owner.create(ws, nil)
	}
	e.rt.busyDelay = 20 * time.Millisecond
	if got := itemsOf(t, owner, ws, ""); len(got) != 20 {
		t.Fatalf("list = %d rows", len(got))
	}
	if peak := e.rt.peak.Load(); peak > listLiveWorkers || peak < 2 {
		t.Fatalf("peak concurrent reads = %d, want 2..%d", peak, listLiveWorkers)
	}
	if n := e.rt.inflight.Load(); n != 0 {
		t.Fatalf("%d reads still running after the reply", n)
	}
}

func TestARowThatIsUnsharedWhileItsStateIsReadIsNotReleased(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	reader := e.invite(owner, ws, "reader@example.com")
	kept := owner.create(ws, nil)
	gone := owner.create(ws, nil)
	for _, c := range []Conversation{kept, gone} {
		owner.expect(http.StatusOK, http.MethodPut, path(ws, fmt.Sprintf("/%d/members/%d", c.ID, reader.id)), map[string]any{"role": "viewer"})
	}
	e.rt.busy = map[int64]bool{e.agentID(kept.ID): true, e.agentID(gone.ID): true}
	var once sync.Once
	e.rt.busyHook = func() {
		once.Do(func() {
			if _, err := e.db.Exec(`DELETE FROM conversation_members WHERE conversation_id = ? AND user_id = ?`, gone.ID, reader.id); err != nil {
				t.Error(err)
			}
		})
	}
	got := itemsOf(t, reader, ws, "?shared=true")
	if _, ok := got[gone.ID]; ok {
		t.Fatalf("a conversation unshared while it was read is in the reply: %+v", got[gone.ID])
	}
	if got[kept.ID].ID != kept.ID {
		t.Fatalf("the kept conversation is missing: %+v", got)
	}
}

func TestARowWhoseIdentityChangedWhileItsStateIsReadKeepsNothingOfTheOldOne(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	conv := owner.create(ws, nil)
	e.rt.busy = map[int64]bool{e.agentID(conv.ID): true}
	e.svc.SetCLIQuestions(&askedQuestions{waits: map[int64]int{conv.ID: 3}})
	var once sync.Once
	e.rt.busyHook = func() {
		once.Do(func() {
			agent := e.agentID(conv.ID)
			e.allowReusedConversationIDs()
			if _, err := e.db.Exec(`DELETE FROM conversations WHERE id = ?`, conv.ID); err != nil {
				t.Error(err)
			}
			if _, err := e.db.Exec(`INSERT INTO conversations (id, workspace_id, owner_id, agent_id, title, usage_mark, has_messages) VALUES (?, ?, ?, ?, '', 0, 1)`,
				conv.ID, ws, owner.id, agent+1000); err != nil {
				t.Error(err)
			}
		})
	}
	got := itemsOf(t, owner, ws, "")[conv.ID]
	if got.ID != conv.ID || got.Running || got.PendingQuestions != 0 || got.Model != nil {
		t.Fatalf("a replaced conversation keeps the old one's state: %+v", got)
	}
}

func TestListReadsTheStateOfAtMostTheNewestHundredRows(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	tx, err := e.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := range listLiveRows + 5 {
		if _, err := tx.Exec(`INSERT INTO conversations (workspace_id, owner_id, agent_id, title, usage_mark, has_messages) VALUES (?, ?, ?, '', 0, 1)`, ws, owner.id, 5000+i); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if got := itemsOf(t, owner, ws, ""); len(got) != listLiveRows+5 {
		t.Fatalf("list = %d rows", len(got))
	}
	if n := e.rt.busyCalls.Load(); n != listLiveRows {
		t.Fatalf("the runtime was asked about %d rows, want %d", n, listLiveRows)
	}
	list := decode[struct {
		Conversations []ConversationListItem `json:"conversations"`
	}](t, owner.expect(http.StatusOK, http.MethodGet, path(ws, ""), nil)).Conversations
	for i, item := range list {
		if item.StateUnknown || item.StateUnchecked != (i >= listLiveRows) {
			t.Fatalf("unexpected live status at index %d: %+v", i, item)
		}
	}
}

func TestAListWhoseSecondReadFailsIsAnErrorAndNotTheFirstRows(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	conv := owner.create(ws, nil)
	e.rt.busy = map[int64]bool{e.agentID(conv.ID): true}
	var once sync.Once
	e.rt.busyHook = func() {
		once.Do(func() {
			if _, err := e.db.Exec(`ALTER TABLE conversation_members RENAME TO conversation_members_away`); err != nil {
				t.Error(err)
			}
		})
	}
	owner.expect(http.StatusInternalServerError, http.MethodGet, path(ws, ""), nil)
}

type excerptRuntime struct {
	Runtime
	calls [][]int64
}

func (r *excerptRuntime) FirstInputs(_ context.Context, ids []int64) (map[string]string, error) {
	r.calls = append(r.calls, ids)
	out := make(map[string]string)
	for _, id := range ids {
		out[fmt.Sprint(id)] = "a private first message"
	}
	return out, nil
}

func TestExcerptsStayInTheOwnersUntitledList(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	viewer := e.invite(owner, ws, "viewer@example.com")
	c := owner.create(ws, nil)
	owner.expect(http.StatusOK, http.MethodPut, path(ws, fmt.Sprintf("/%d/members/%d", c.ID, viewer.id)), map[string]any{"role": "viewer"})
	rt := &excerptRuntime{Runtime: e.rt}
	e.svc.agent = func(context.Context) (Runtime, error) { return rt, nil }
	if got := itemsOf(t, owner, ws, "")[c.ID]; got.Excerpt != "a private first message" || got.Title != "" {
		t.Fatalf("owner row = %+v", got)
	}
	if len(rt.calls) != 1 || len(rt.calls[0]) != 1 || rt.calls[0][0] != e.agentID(c.ID) {
		t.Fatalf("batch calls = %v", rt.calls)
	}
	for _, url := range []string{path(ws, "?shared=true"), path(ws, fmt.Sprintf("/%d", c.ID))} {
		body := viewer.expect(http.StatusOK, http.MethodGet, url, nil).Body.String()
		if strings.Contains(body, "excerpt") || strings.Contains(body, "a private first message") {
			t.Fatalf("viewer reply leaked excerpt: %s", body)
		}
	}
	if got := decode[ConversationDetail](t, owner.expect(http.StatusOK, http.MethodGet, path(ws, fmt.Sprintf("/%d", c.ID)), nil)); got.Excerpt != "a private first message" || got.ID != c.ID {
		t.Fatalf("owner detail = %+v", got)
	}
	owner.expect(http.StatusOK, http.MethodPatch, path(ws, fmt.Sprintf("/%d", c.ID)), map[string]any{"title": "Named"})
	if body := owner.expect(http.StatusOK, http.MethodGet, path(ws, fmt.Sprintf("/%d", c.ID)), nil).Body.String(); strings.Contains(body, "excerpt") {
		t.Fatalf("a named conversation's detail has an excerpt: %s", body)
	}
	for _, item := range []ConversationListItem{itemsOf(t, owner, ws, "")[c.ID], itemsOf(t, viewer, ws, "?shared=true")[c.ID]} {
		if item.Title != "Named" || item.Excerpt != "" {
			t.Fatalf("renamed row = %+v", item)
		}
	}
	if len(rt.calls) != 2 {
		t.Fatalf("requested excerpt for viewer or named row: %v", rt.calls)
	}
}

type hangingExcerptRuntime struct {
	Runtime
}

func (r *hangingExcerptRuntime) FirstInputs(ctx context.Context, _ []int64) (map[string]string, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestASlowExcerptReadDoesNotUseUpTheLiveStateBudget(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	e.rt.busy = map[int64]bool{e.agentID(c.ID): true}
	e.svc.agent = func(context.Context) (Runtime, error) { return &hangingExcerptRuntime{Runtime: e.rt}, nil }
	e.svc.listWait = 5 * time.Second
	e.svc.excerptWait = 200 * time.Millisecond
	start := time.Now()
	got := itemsOf(t, owner, ws, "")[c.ID]
	if !got.Running || got.StateUnknown || got.Excerpt != "" {
		t.Fatalf("row with a hanging excerpt read = %+v", got)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("the list waited %v", time.Since(start))
	}
	d := decode[ConversationDetail](t, owner.expect(http.StatusOK, http.MethodGet, path(ws, fmt.Sprintf("/%d", c.ID)), nil))
	if d.ID != c.ID || d.Excerpt != "" {
		t.Fatalf("detail with a hanging excerpt read = %+v", d)
	}
}

func TestArchivedRowsKeepTheirExcerptWithoutLiveReads(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	owner.expect(http.StatusOK, http.MethodPatch, path(ws, fmt.Sprintf("/%d", c.ID)), map[string]any{"archived": true})
	e.svc.agent = func(context.Context) (Runtime, error) { return &excerptRuntime{Runtime: e.rt}, nil }
	before := e.rt.busyCalls.Load()
	got := itemsOf(t, owner, ws, "?archived=true")[c.ID]
	if got.Excerpt != "a private first message" || got.StateUnknown || got.Running {
		t.Fatalf("an archived row = %+v", got)
	}
	if n := e.rt.busyCalls.Load(); n != before {
		t.Fatalf("the archived list read live state %d times", n-before)
	}
}
