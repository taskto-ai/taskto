package conversations

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/schedule"
)

type childRuntime struct {
	*fakeRuntime
	status      map[int64]string
	statusFail  map[int64]error
	loseReply   bool
	proofs      map[int64]string
	requests    map[int64]string
	settled     map[int64]string
	afterSend   func(id int64)
	outcome     string
	afterStatus func(id int64)
}

const submissionStride = 100000

func (r *childRuntime) Submit(ctx context.Context, conv int64, in agentrt.Input) (int64, error) {
	sub, _, err := r.admit(ctx, conv, in)
	return sub, err
}

func (r *childRuntime) admit(ctx context.Context, conv int64, in agentrt.Input) (int64, bool, error) {
	id, created, err := r.submit(ctx, conv, in)
	if err != nil {
		return 0, false, err
	}
	sub := conv + 1000 + (id-1001)*submissionStride
	r.mu.Lock()
	if r.proofs == nil {
		r.proofs = map[int64]string{}
	}
	if created && in.AdmissionProof != "" {
		r.proofs[sub] = in.AdmissionProof
	}
	if r.loseReply {
		r.mu.Unlock()
		return 0, false, errors.New("the reply was lost")
	}
	if r.requests == nil {
		r.requests = map[int64]string{}
	}
	r.requests[sub] = in.RequestID
	hook := r.afterSend
	r.mu.Unlock()
	if hook != nil {
		hook(sub)
	}
	return sub, created, nil
}

func (r *childRuntime) SubmitWithProof(ctx context.Context, conv int64, in agentrt.Input) (agentrt.SubmitResult, error) {
	sub, created, err := r.admit(ctx, conv, in)
	if err != nil {
		return agentrt.SubmitResult{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return agentrt.SubmitResult{SubmissionID: sub, AdmissionProof: r.proofs[sub], Created: created}, nil
}

func (r *childRuntime) SubmissionStatus(_ context.Context, id int64) (agentrt.SubmissionStatus, error) {
	conv := (id - 1000) % submissionStride
	if r.afterStatus != nil {
		r.afterStatus(id)
	}
	if err := r.statusFail[conv]; err != nil {
		return agentrt.SubmissionStatus{}, err
	}
	r.mu.Lock()
	state := r.settled[id]
	r.mu.Unlock()
	if state == "" {
		state = r.status[id-1000]
	}
	if state == "" {
		state = r.status[conv]
	}
	if state == "" {
		state = "placed"
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return agentrt.SubmissionStatus{ConversationID: conv, Status: state, Outcome: r.outcome, Answer: 11, RequestID: r.requests[id], AdmissionProof: r.proofs[id]}, nil
}

type childEnv struct {
	*env
	owner   *client
	p       Principal
	space   int64
	clock   testClock
	runtime *childRuntime
	sub     int64
	sends   int
	token   string
}

func newChildEnv(t *testing.T) *childEnv {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	p, err := PrincipalOf(t.Context(), e.db, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	f := &childEnv{env: e, owner: owner, p: p, runtime: &childRuntime{fakeRuntime: e.rt, status: map[int64]string{}, statusFail: map[int64]error{}}}
	if err := e.db.QueryRow("SELECT id FROM spaces WHERE workspace_id=? AND owner_id=?", ws, owner.id).Scan(&f.space); err != nil {
		t.Fatal(err)
	}
	e.rt.settle = make(chan struct{})
	e.rt.rawEntries = map[int64][]json.RawMessage{}
	e.svc.agent = func(context.Context) (Runtime, error) { return f.runtime, nil }
	f.enable()
	return f
}

func (f *childEnv) enable() {
	spaces := access.New(f.db, nil)
	sch := schedule.New(f.db, spaces, schedule.Options{Clock: f.clock.now})
	if err := f.svc.EnableChildren(f.t.Context(), sch, spaces); err != nil {
		f.t.Fatal(err)
	}
	f.svc.childSettle = 0
}

func (f *childEnv) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.db.Exec(query, args...); err != nil {
		f.t.Fatal(err)
	}
}

func (f *childEnv) request(folder string, deps ...int64) ChildRequest {
	return ChildRequest{Title: "Research", Prompt: "Read the source.", Key: folder, Folder: folder, Space: f.space, DependsOn: deps}
}

func (f *childEnv) queue(folder string, deps ...int64) int64 {
	f.t.Helper()
	id, err := f.svc.QueueChild(f.t.Context(), f.p, f.request(folder, deps...))
	if err != nil {
		f.t.Fatal(err)
	}
	return id
}

func (f *childEnv) tick() {
	f.clock.advance(6 * time.Second)
	f.svc.sched.RunDue(f.t.Context())
}

func (f *childEnv) expect(id int64, want string) int64 {
	f.t.Helper()
	var state string
	var agent int64
	if err := f.db.QueryRow(`SELECT b.state,coalesce(c.agent_id,0) FROM conversation_children b LEFT JOIN conversations c ON c.origin='child:'||b.id WHERE b.id=?`, id).Scan(&state, &agent); err != nil {
		f.t.Fatal(err)
	}
	if state != want {
		f.t.Fatalf("job %d: got %s, want %s", id, state, want)
	}
	return agent
}

func (f *childEnv) finish(agent int64) {
	f.runtime.status[agent] = "done"
	f.rt.mu.Lock()
	defer f.rt.mu.Unlock()
	f.rt.rawEntries[agent] = []json.RawMessage{json.RawMessage(`{"id":11,"model":[{"role":"assistant","content":[{"type":"text","text":"finished"}]}]}`)}
}

func TestChildrenCapacityAndDependencies(t *testing.T) {
	f := newChildEnv(t)
	a, b := f.queue("a"), f.queue("b")
	d := f.queue("d", a, b)
	c, e := f.queue("c"), f.queue("e")
	f.tick()
	first := f.expect(a, "running")
	second := f.expect(b, "running")
	f.expect(c, "running")
	if f.expect(d, "queued") != 0 || f.expect(e, "queued") != 0 || len(f.rt.created) != 4 {
		t.Fatal("created a blocked child")
	}
	f.finish(first)
	f.tick()
	f.expect(a, "done")
	f.expect(e, "running")
	if f.expect(d, "queued") != 0 {
		t.Fatal("second prerequisite still running")
	}
	f.finish(second)
	f.tick()
	f.expect(b, "done")
	f.expect(d, "running")
}

func TestChildrenCapacityAcrossParentsAndWorkspaces(t *testing.T) {
	f := newChildEnv(t)
	for i := range childCapacity {
		f.queue(fmt.Sprint(i))
	}
	f.tick()
	other := f.invite(f.owner, f.p.Workspace, "member@example.com")
	for _, user := range []*client{f.owner, other} {
		ws := f.workspace(user)
		c := user.create(ws, nil)
		p, err := PrincipalOf(t.Context(), f.db, c.ID)
		if err != nil {
			t.Fatal(err)
		}
		req := f.request("next")
		if err := f.db.QueryRow("SELECT id FROM spaces WHERE owner_id=? AND workspace_id=?", user.id, ws).Scan(&req.Space); err != nil {
			t.Fatal(err)
		}
		id, err := f.svc.QueueChild(t.Context(), p, req)
		if err != nil {
			t.Fatal(err)
		}
		f.tick()
		if user == f.owner {
			f.expect(id, "queued")
		} else {
			f.expect(id, "running")
		}
	}
}

func TestChildrenFailedPrerequisiteNeverCreatesConversation(t *testing.T) {
	f := newChildEnv(t)
	a := f.queue("a")
	b := f.queue("b", a)
	f.tick()
	f.runtime.status[f.expect(a, "running")] = "unanswered"
	f.tick()
	f.expect(a, "failed")
	if f.expect(b, "failed") != 0 || len(f.rt.created) != 2 {
		t.Fatal("failed prerequisite started a child")
	}
	if _, err := f.svc.QueueChild(t.Context(), f.p, f.request("later", b)); !errors.Is(err, ErrChildDependency) {
		t.Fatal(err)
	}
}

func TestChildrenPrivateOwnerAndParentBound(t *testing.T) {
	f := newChildEnv(t)
	other := f.invite(f.owner, f.p.Workspace, "member@example.com")
	a := f.queue("mine")
	for _, change := range []func(*Principal){
		func(p *Principal) { p.User = other.id }, func(p *Principal) { p.Workspace++ }, func(p *Principal) { p.AgentConversation++ },
	} {
		p := f.p
		change(&p)
		if _, err := f.svc.QueueChild(t.Context(), p, f.request("private")); !errors.Is(err, ErrInactive) {
			t.Fatalf("%+v: %v", p, err)
		}
	}
	c := f.owner.create(f.p.Workspace, nil)
	p, err := PrincipalOf(t.Context(), f.db, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, deps := range [][]int64{{a}, {a + 100}, {a, a}} {
		if _, err := f.svc.QueueChild(t.Context(), p, f.request("other", deps...)); !errors.Is(err, ErrChildDependency) {
			t.Fatal(err)
		}
	}
	f.exec("INSERT INTO conversation_members (conversation_id,user_id,role) VALUES (?,?,'viewer')", f.p.Conversation, other.id)
	if _, err := f.svc.QueueChild(t.Context(), f.p, f.request("more")); !errors.Is(err, ErrShared) {
		t.Fatal(err)
	}
	f.tick()
	if f.expect(a, "stopped") != 0 {
		t.Fatal("shared parent dispatched")
	}
}

func TestChildrenReserveFoldedFolderTreeUntilSettled(t *testing.T) {
	f := newChildEnv(t)
	a := f.queue("Café/Docs")
	for _, folder := range []string{"Café/Docs", "CAFE\u0301/docs", "café", "Café/Docs/sub"} {
		req := f.request(folder)
		req.Key = "new"
		if _, err := f.svc.QueueChild(t.Context(), f.p, req); !errors.Is(err, ErrChildFolder) {
			t.Fatalf("%q: %v", folder, err)
		}
	}
	if _, err := f.svc.QueueChild(t.Context(), f.p, f.request("Café/../Docs")); !errors.Is(err, ErrChildRequest) {
		t.Fatal(err)
	}
	f.queue("Café/Docs2")
	f.tick()
	f.finish(f.expect(a, "running"))
	f.tick()
	f.queue("café/docs")
}

func TestChildrenRetryAfterLostSubmissionAndRestart(t *testing.T) {
	f := newChildEnv(t)
	f.admitsBriefly()
	a := f.queue("a")
	if f.queue("a") != a {
		t.Fatal("new job on duplicate")
	}
	req := f.request("a")
	req.Prompt = "changed"
	if _, err := f.svc.QueueChild(t.Context(), f.p, req); !errors.Is(err, ErrChildRequest) {
		t.Fatal(err)
	}
	lost := &lostAnswer{fakeRuntime: f.rt, lose: 1}
	f.svc.agent = func(context.Context) (Runtime, error) { return lost, nil }
	f.tick()
	agent := f.expect(a, "starting")
	f.exec("DELETE FROM scheduled_jobs WHERE kind=?", childrenKind)
	f.enable()
	f.tick()
	if f.expect(a, "running") != agent || len(f.rt.inputs[agent]) != 1 || len(f.rt.created) != 2 {
		t.Fatal("recovery repeated the turn")
	}
}

func TestChildrenReceiveNoApprovalOrCapability(t *testing.T) {
	f := newChildEnv(t)
	f.exec("UPDATE conversations SET cli_permissions='allow_all', effort='high' WHERE id=?", f.p.Conversation)
	f.svc.SetCapabilities(func(int64, int64) string { return "capability" })
	q := &fakeQuestions{user: f.p.User, conv: f.p.Conversation, q: cliworker.PermissionRequest{ID: "pending"}}
	f.svc.SetCLIQuestions(q)
	req := f.request("work")
	req.Prompt = "approve pending"
	id, err := f.svc.QueueChild(t.Context(), f.p, req)
	if err != nil {
		t.Fatal(err)
	}
	f.tick()
	agent := f.expect(id, "running")
	var child int64
	var permissions string
	if err := f.db.QueryRow("SELECT id,cli_permissions FROM conversations WHERE agent_id=?", agent).Scan(&child, &permissions); err != nil {
		t.Fatal(err)
	}
	in := f.rt.inputs[agent][0]
	if permissions != "ask" || in.Capability != "" || in.Effort != "high" || f.rt.created[1] != defaultModel || q.answered != nil {
		t.Fatalf("permissions %s, input %+v, model %+v", permissions, in, f.rt.created[1])
	}
	f.owner.expect(http.StatusNotFound, http.MethodPost, path(f.p.Workspace, fmt.Sprintf("/%d/cli-permissions/pending", child)), map[string]bool{"allow": true})
	if q.answered != nil {
		t.Fatal("child answered a question in its parent")
	}
	p, err := PrincipalOf(t.Context(), f.db, child)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.QueueChild(t.Context(), p, f.request("nested")); !errors.Is(err, ErrChildRequest) {
		t.Fatal(err)
	}
	req = f.request("coding")
	req.Model = agentrt.ModelRef{Provider: "cli-claude", ModelID: "model"}
	if _, err := f.svc.QueueChild(t.Context(), f.p, req); !errors.Is(err, ErrChildAccount) {
		t.Fatal(err)
	}
	if _, err := f.svc.Start(t.Context(), Start{Workspace: f.p.Workspace, User: f.p.User, Origin: Origin{Kind: "child", Key: "child:99"}, Prompt: "start", Tools: true}); !errors.Is(err, ErrOrigin) {
		t.Fatal(err)
	}
}

func (f *childEnv) abortedOnce(agent int64) bool {
	return f.rt.aborts[agent] == 0 && len(f.rt.targeted[agent]) == 1
}

func (f *childEnv) stop() {
	f.owner.expect(http.StatusNoContent, http.MethodPost, path(f.p.Workspace, fmt.Sprintf("/%d/stop", f.p.Conversation)), map[string]any{})
}

func TestChildrenParentStopIsScopedAndDurable(t *testing.T) {
	f := newChildEnv(t)
	a := f.queue("a")
	b := f.queue("b", a)
	c := f.owner.create(f.p.Workspace, nil)
	p, err := PrincipalOf(t.Context(), f.db, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	other, err := f.svc.QueueChild(t.Context(), p, f.request("other"))
	if err != nil {
		t.Fatal(err)
	}
	f.tick()
	agent := f.expect(a, "running")
	unrelated := f.expect(other, "running")
	f.stop()
	f.enable()
	f.tick()
	f.expect(a, "stopped")
	f.expect(other, "running")
	if f.expect(b, "stopped") != 0 || !f.abortedOnce(agent) || f.rt.aborts[unrelated] != 0 || len(f.rt.targeted[unrelated]) != 0 || f.rt.aborts[f.p.AgentConversation] != 1 {
		t.Fatalf("aborts %v", f.rt.aborts)
	}
}

func TestChildrenStopRacingSubmissionIsRetried(t *testing.T) {
	f := newChildEnv(t)
	a := f.queue("a")
	f.rt.onSubmit = f.stop
	f.tick()
	agent := f.expect(a, "stopping")
	if agent == 0 || len(f.rt.inputs[agent]) != 1 {
		t.Fatal("did not race submission")
	}
	f.rt.setErr(errors.New("unavailable"))
	f.tick()
	f.expect(a, "stopping")
	f.rt.setErr(nil)
	f.tick()
	f.expect(a, "stopped")
	if !f.abortedOnce(agent) {
		t.Fatal(f.rt.aborts, f.rt.targeted)
	}
}

func (f *childEnv) sharedSpace() {
	if err := f.db.QueryRow("INSERT INTO spaces(workspace_id,kind,name) VALUES (?,'shared','Projects') RETURNING id", f.p.Workspace).Scan(&f.space); err != nil {
		f.t.Fatal(err)
	}
	f.exec("INSERT INTO space_members(space_id,user_id,role) VALUES (?,?,'editor')", f.space, f.p.User)
}

func TestChildrenRecheckSpaceBeforeSubmit(t *testing.T) {
	f := newChildEnv(t)
	f.sharedSpace()
	a := f.queue("a")
	f.rt.onEntries = func() { f.exec("UPDATE space_members SET role='viewer' WHERE space_id=?", f.space) }
	f.tick()
	f.tick()
	f.expect(a, "stopped")
	if len(f.rt.inputs) != 0 {
		t.Fatal("submitted after losing write access")
	}
}

func TestChildrenAbortOnAccessLoss(t *testing.T) {
	for _, test := range []string{"space", "workspace", "archive", "disabled"} {
		t.Run(test, func(t *testing.T) {
			f := newChildEnv(t)
			f.sharedSpace()
			a := f.queue("a")
			b := f.queue("b", a)
			f.tick()
			agent := f.expect(a, "running")
			switch test {
			case "workspace":
				f.exec("DELETE FROM memberships WHERE user_id=? AND workspace_id=?", f.p.User, f.p.Workspace)
			case "space":
				f.exec("DELETE FROM space_members WHERE space_id=?", f.space)
				f.exec("INSERT INTO space_members(space_id,user_id,role) VALUES (?,?,'editor')", f.space, f.p.User)
			case "archive":
				f.exec("UPDATE conversations SET archived_at='now' WHERE id=?", f.p.Conversation)
			case "disabled":
				f.exec("UPDATE users SET disabled_at='now' WHERE id=?", f.p.User)
			}
			f.tick()
			f.expect(a, "stopped")
			want := "stopped"
			if test == "disabled" {
				want = "queued"
			}
			if f.expect(b, want) != 0 || !f.abortedOnce(agent) {
				t.Fatal("access loss did not abort and block queued work")
			}
		})
	}
}

func TestChildrenCheckGenerationAndDisabledOwnerAtDispatch(t *testing.T) {
	f := newChildEnv(t)
	a := f.queue("hold")
	f.exec("UPDATE users SET disabled_at='now' WHERE id=?", f.p.User)
	f.tick()
	if f.expect(a, "queued") != 0 {
		t.Fatal("dispatched when disabled")
	}
	f.exec("UPDATE users SET disabled_at=NULL WHERE id=?", f.p.User)
	f.exec("UPDATE conversation_children SET generation=generation+1 WHERE id=?", a)
	f.tick()
	if f.expect(a, "stopped") != 0 {
		t.Fatal("dispatched into another generation")
	}
}

func TestChildrenIsolatedFoldersDoNotConflict(t *testing.T) {
	f := newChildEnv(t)
	f.queue("named")
	for _, key := range []string{"one", "two"} {
		req := f.request(key)
		req.Folder = ""
		if _, err := f.svc.QueueChild(t.Context(), f.p, req); err != nil {
			t.Fatal(err)
		}
	}
	f.tick()
	if len(f.rt.created) != 4 {
		t.Fatal(f.rt.created)
	}
}

func TestChildrenRestartPollsOnlyTheClaimedSubmission(t *testing.T) {
	f := newChildEnv(t)
	a := f.queue("first")
	b := f.queue("second", a)
	f.tick()
	agent := f.expect(a, "running")
	f.finish(agent)
	f.exec("UPDATE conversation_children SET state='starting' WHERE id=?", a)
	f.enable()
	f.tick()
	f.expect(a, "done")
	f.expect(b, "running")
	if len(f.rt.inputs[agent]) != 1 || len(f.rt.created) != 3 {
		t.Fatal("repeated a recorded submission")
	}
}

func TestChildrenRuntimeOutageDoesNotLoseStopOrReplay(t *testing.T) {
	f := newChildEnv(t)
	a := f.queue("first")
	f.svc.agent = nil
	if f.queue("first") != a {
		t.Fatal("duplicate while offline")
	}
	f.owner.expect(http.StatusServiceUnavailable, http.MethodPost, path(f.p.Workspace, fmt.Sprintf("/%d/stop", f.p.Conversation)), map[string]any{})
	f.tick()
	if f.expect(a, "stopped") != 0 {
		t.Fatal("queued child dispatched after stop")
	}
}

func TestChildrenOnlyReserveTheSameWritableTarget(t *testing.T) {
	f := newChildEnv(t)
	f.sharedSpace()
	f.queue("docs")
	other := f.invite(f.owner, f.p.Workspace, "editor@example.com")
	c := other.create(f.p.Workspace, nil)
	p, err := PrincipalOf(t.Context(), f.db, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	req := f.request("docs")
	if _, err := f.svc.QueueChild(t.Context(), p, req); !errors.Is(err, access.ErrNotFound) {
		t.Fatal(err)
	}
	f.exec("INSERT INTO space_members(space_id,user_id,role) VALUES (?,?,'editor')", f.space, other.id)
	if _, err := f.svc.QueueChild(t.Context(), p, req); !errors.Is(err, ErrChildFolder) {
		t.Fatal(err)
	}
	if err := f.db.QueryRow("SELECT id FROM spaces WHERE owner_id=? AND workspace_id=?", other.id, f.p.Workspace).Scan(&req.Space); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.QueueChild(t.Context(), p, req); err != nil {
		t.Fatal(err)
	}
}

func TestChildrenDoNotAbortLaterWork(t *testing.T) {
	f := newChildEnv(t)
	id := f.queue("first")
	f.tick()
	agent := f.expect(id, "running")
	f.finish(agent)
	f.stop()
	f.tick()
	f.expect(id, "stopped")
	if f.rt.aborts[agent] != 0 || len(f.rt.targeted[agent]) != 1 || f.rt.targeted[agent][0].SubmissionID != agent+1000 {
		t.Fatal("aborted more than the settled child turn", f.rt.aborts, f.rt.targeted)
	}
}

func TestChildrenRejectStaleSchedulerClaim(t *testing.T) {
	f := newChildEnv(t)
	id := f.queue("first")
	f.rt.onEntries = func() { f.exec("UPDATE scheduled_jobs SET lease=lease+1 WHERE kind=?", childrenKind) }
	f.tick()
	f.expect(id, "starting")
	if len(f.rt.inputs) != 0 {
		t.Fatal("submitted after losing the scheduler claim")
	}
}

func TestChildrenQueueLimitStillAllowsRetries(t *testing.T) {
	f := newChildEnv(t)
	first := f.queue("first")
	for i := 1; i < childLimit; i++ {
		f.queue(fmt.Sprint(i))
	}
	if _, err := f.svc.QueueChild(t.Context(), f.p, f.request("extra")); !errors.Is(err, ErrChildLimit) {
		t.Fatalf("full queue returned %v", err)
	}
	if f.queue("first") != first {
		t.Fatal("could not recover the original job")
	}
}

func TestChildrenForeignSubmissionCannotReleaseDependents(t *testing.T) {
	f := newChildEnv(t)
	a := f.queue("a")
	b := f.queue("b", a)
	f.tick()
	agent := f.expect(a, "running")
	f.finish(agent)
	f.svc.agent = func(context.Context) (Runtime, error) {
		return &pollingRuntime{Runtime: f.rt, status: agentrt.SubmissionStatus{ConversationID: agent + 1, Status: "done", Answer: 11}}, nil
	}
	f.tick()
	f.expect(a, "failed")
	if f.expect(b, "failed") != 0 {
		t.Fatal("foreign submission released dependency")
	}
}

func TestChildrenKeepServerJobsWhenMembershipEnds(t *testing.T) {
	f := newChildEnv(t)
	kinds := []string{"account.purge", "app.reminder-resync", "app.reminder-catch-up", string(childrenKind), "ordinary"}
	for _, kind := range kinds {
		f.exec("INSERT INTO scheduled_jobs (kind,user_id,workspace_id,dedupe_key,run_at,created_at,updated_at) VALUES (?,?,?,'membership-test',?4,?4,?4)", kind, f.owner.id, f.p.Workspace, "2027-01-01T00:00:00.000Z")
	}
	f.exec("DELETE FROM memberships WHERE user_id=? AND workspace_id=?", f.owner.id, f.p.Workspace)
	for _, kind := range kinds {
		if got := f.count("SELECT count(*) FROM scheduled_jobs WHERE kind=? AND dedupe_key='membership-test'", kind); (got == 1) != (kind != "ordinary") {
			t.Errorf("%s remaining jobs: %d", kind, got)
		}
	}
}

func TestChildrenRemoveParentDuringSubmit(t *testing.T) {
	f := newChildEnv(t)
	id := f.queue("a")
	f.queue("b", id)
	f.rt.onSubmit = func() { f.exec("DELETE FROM conversations WHERE id=?", f.p.Conversation) }
	f.tick()
	if f.count("SELECT count(*) FROM conversation_child_aborts") != 1 || len(f.rt.created) != 2 {
		t.Fatal("lost the abort or dispatched a dependent")
	}
	var agent int64
	if err := f.db.QueryRow("SELECT agent_id FROM conversation_child_aborts").Scan(&agent); err != nil {
		t.Fatal(err)
	}
	f.exec("DELETE FROM scheduled_jobs WHERE kind=?", childrenKind)
	f.enable()
	f.rt.setErr(errors.New("offline"))
	f.tick()
	f.rt.setErr(nil)
	f.tick()
	f.tick()
	if !f.abortedOnce(agent) || f.count("SELECT count(*) FROM conversation_child_aborts") != 0 {
		t.Fatalf("aborts %v", f.rt.aborts)
	}
}

func TestChildrenTransientAccessLossIsFinal(t *testing.T) {
	f := newChildEnv(t)
	f.sharedSpace()
	id := f.queue("a")
	f.tick()
	agent := f.expect(id, "running")
	f.exec("UPDATE space_members SET role='viewer' WHERE space_id=?", f.space)
	f.exec("UPDATE space_members SET role='editor' WHERE space_id=?", f.space)
	f.tick()
	f.expect(id, "stopped")
	if !f.abortedOnce(agent) {
		t.Fatal("turn survived a demotion")
	}
}

func TestChildrenFailingRowDoesNotStarveSibling(t *testing.T) {
	f := newChildEnv(t)
	a, b := f.queue("a"), f.queue("b")
	f.exec(fmt.Sprintf("CREATE TRIGGER fault BEFORE UPDATE OF state ON conversation_children WHEN OLD.id=%d BEGIN SELECT RAISE(ABORT, 'fault'); END", a))
	f.tick()
	f.expect(a, "queued")
	f.expect(b, "running")
	f.exec("DROP TRIGGER fault")
	f.tick()
	f.expect(a, "running")
}

func TestChildrenSurviveAnExtendedRuntimeOutage(t *testing.T) {
	f := newChildEnv(t)
	a := f.queue("a")
	f.tick()
	agent := f.expect(a, "running")
	runtime := f.svc.agent
	f.svc.agent = nil
	for range 7 {
		f.tick()
		f.expect(a, "running")
	}
	f.svc.agent = runtime
	f.finish(agent)
	f.tick()
	f.expect(a, "done")
	if f.rt.aborts[agent] != 0 || len(f.rt.targeted[agent]) != 0 {
		t.Fatal("the outage aborted the child")
	}
}

func TestChildrenParentRemovalRechecksSubmissionRecordedAfterDeletion(t *testing.T) {
	f := newChildEnv(t)
	f.queue("a")
	f.rt.onSubmit = func() { f.exec("DELETE FROM conversations WHERE id=?", f.p.Conversation) }
	f.tick()
	var agent int64
	if err := f.db.QueryRow("SELECT agent_id FROM conversation_child_aborts WHERE submission=0").Scan(&agent); err != nil {
		t.Fatal(err)
	}
	f.finish(agent)
	f.tick()
	if f.rt.aborts[agent] != 0 || len(f.rt.targeted[agent]) != 1 || f.rt.targeted[agent][0].SubmissionID != agent+1000 || f.count("SELECT count(*) FROM conversation_child_aborts") != 0 {
		t.Fatal("a delayed abort did not name the submission recorded after the deletion", f.rt.aborts, f.rt.targeted)
	}
}

func TestChildrenFailedCodingTurnCannotReleaseDependents(t *testing.T) {
	f := newChildEnv(t)
	a := f.queue("a")
	b := f.queue("b", a)
	f.tick()
	agent := f.expect(a, "running")
	f.finish(agent)
	f.svc.agent = func(context.Context) (Runtime, error) {
		return &pollingRuntime{Runtime: f.rt, status: agentrt.SubmissionStatus{ConversationID: agent, Status: "done", Answer: 11, Outcome: "failed"}}, nil
	}
	f.tick()
	f.expect(a, "failed")
	if f.expect(b, "failed") != 0 {
		t.Fatal("failed turn released dependency")
	}
}
