//go:build unix

package cliaccounts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/toolapproval"
)

func (c *computerTools) secondTurn(name string) *computerTools {
	second := *c
	second.conv = c.conversation(c.owner)
	second.execution = fmtID(second.conv, name)
	second.open()
	return &second
}

func (c *computerTools) allowed(admit NodeAdmit, call string) string {
	c.t.Helper()
	id := c.ask(admit, call)
	if err := c.answer(id, true); err != nil {
		c.t.Fatal(err)
	}
	return id
}

func (c *computerTools) setMode(mode string) {
	c.exec(`UPDATE conversations SET cli_permissions = ? WHERE id = ?`, mode, c.conv)
}

func TestAnApprovalIsNeededEvenWhenTheConversationNowAllowsEverything(t *testing.T) {
	c := newComputerTools(t)
	admit := c.admit(c.token, c.n.id)
	call := c.writeCall("mode.md")
	id := c.allowed(admit, call)
	if !c.runWith(admit, call, id) {
		t.Fatal("the allowed call did not run")
	}
	c.setMode("allow_all")
	w := c.postApproved(admit, call, id)
	if code, _ := structured(w); ran(w) || code != string(apierr.CodeNodeToolApprovalRefused) {
		t.Fatalf("a used approval ran under allow all: %d %s", w.Code, w.Body)
	}
	if !ran(c.post(admit, c.writeCall("fresh.md"))) {
		t.Fatal("a call with no approval did not follow the conversation's mode")
	}
	c.setMode("ask")
	other := c.writeCall("reverse.md")
	second := c.allowed(admit, other)
	c.setMode("allow_all")
	if !c.runWith(admit, other, second) || c.state(second) != "used" {
		t.Fatalf("an approval under allow all was not consumed: %q", c.state(second))
	}
	c.setMode("ask")
	if c.runWith(admit, other, second) {
		t.Fatal("the approval ran a second time after the mode changed back")
	}
}

func TestAnExpiredQuestionIsReplacedAndNeverClaimed(t *testing.T) {
	for _, state := range []string{"pending", "allowed"} {
		t.Run(state, func(t *testing.T) {
			c := newComputerTools(t)
			clock := &testClock{t: time.Now()}
			c.svc.clock = clock.now
			admit := c.admit(c.token, c.n.id)
			call := c.writeCall("late.md")
			id := c.ask(admit, call)
			if state == "allowed" {
				if err := c.answer(id, true); err != nil {
					t.Fatal(err)
				}
			}
			expires := int64(c.count(`SELECT expires_at FROM node_tool_approvals WHERE id = ?`, id))
			clock.t = time.UnixMilli(expires - 1)
			if again := c.ask(admit, call); again != id {
				t.Fatalf("a live question was not reused: %q", again)
			}
			clock.t = time.UnixMilli(expires)
			if c.runWith(admit, call, id) {
				t.Fatal("an expired approval ran")
			}
			fresh := c.ask(admit, call)
			if fresh == id || c.state(fresh) != "pending" || c.state(id) != "expired" {
				t.Fatalf("fresh %q is %q and the old one %q", fresh, c.state(fresh), c.state(id))
			}
			if c.runWith(admit, call, id) {
				t.Fatal("the old approval ran after a fresh question was made")
			}
			if c.rows(c.execution) != 2 {
				t.Fatalf("%d rows", c.rows(c.execution))
			}
		})
	}
}

func TestConcurrentIdenticalRetriesAfterExpiryMakeOneQuestion(t *testing.T) {
	c := newComputerTools(t)
	clock := &testClock{t: time.Now()}
	c.svc.clock = clock.now
	admit := c.admit(c.token, c.n.id)
	call := c.writeCall("burst.md")
	old := c.ask(admit, call)
	clock.t = time.UnixMilli(int64(c.count(`SELECT expires_at FROM node_tool_approvals WHERE id = ?`, old)))
	var wg sync.WaitGroup
	ids := make([]string, 6)
	for i := range ids {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := c.post(admit, call)
			_, ids[i] = structured(w)
		}()
	}
	wg.Wait()
	for _, id := range ids {
		if id == "" || id == old || id != ids[0] {
			t.Fatalf("the retries got %v (old %q)", ids, old)
		}
	}
	if c.count(`SELECT count(*) FROM node_tool_approvals WHERE state = 'pending'`) != 1 {
		t.Fatal("more than one pending question")
	}
}

var endings = map[string]func(c *computerTools){
	"the turn is stopped": func(c *computerTools) {
		c.exec(`UPDATE node_turns SET ended_at = started_at, end_kind = 'stopped' WHERE execution = ?`, c.execution)
	},
	"the computer is removed": func(c *computerTools) { c.exec(`UPDATE nodes SET removed_at = 1 WHERE id = ?`, c.n.id) },
	"the workspace is taken off the computer": func(c *computerTools) {
		c.exec(`DELETE FROM node_workspaces WHERE node_id = ?`, c.n.id)
	},
	"the owner is disabled": func(c *computerTools) {
		c.exec(`UPDATE users SET disabled_at = datetime('now') WHERE id = ?`, c.owner.id)
	},
	"the conversation is archived": func(c *computerTools) {
		c.exec(`UPDATE conversations SET archived_at = datetime('now') WHERE id = ?`, c.conv)
	},
	"the conversation is deleted": func(c *computerTools) { c.exec(`DELETE FROM conversations WHERE id = ?`, c.conv) },
	"the account is removed":      func(c *computerTools) { c.exec(`DELETE FROM cli_accounts WHERE id = ?`, c.acct.id) },
	"the computer's row is deleted": func(c *computerTools) {
		c.exec(`DELETE FROM nodes WHERE id = ?`, c.n.id)
	},
}

func TestQuestionsGoWithTheirTurnAtEveryEnding(t *testing.T) {
	for name, end := range endings {
		t.Run(name, func(t *testing.T) {
			c := newComputerTools(t)
			admit := c.admit(c.token, c.n.id)
			id := c.ask(admit, c.writeCall("gone.md"))
			if name == "the conversation is deleted" || name == "the computer's row is deleted" {
				c.exec(`PRAGMA foreign_keys = ON`)
			}
			end(c)
			if c.rows(c.execution) != 0 || c.state(id) != "none" {
				t.Fatalf("%d rows are left, the question is %q", c.rows(c.execution), c.state(id))
			}
		})
	}
	t.Run("another execution's questions stay", func(t *testing.T) {
		c := newComputerTools(t)
		second := c.secondTurn("t2")
		keep := second.ask(second.admit(second.token, second.n.id), second.writeCall("kept.md"))
		c.ask(c.admit(c.token, c.n.id), c.writeCall("gone.md"))
		endings["the turn is stopped"](c)
		if c.rows(c.execution) != 0 || c.state(keep) != "pending" {
			t.Fatalf("%d rows, the other question is %q", c.rows(c.execution), c.state(keep))
		}
	})
	t.Run("a restored grant brings nothing back", func(t *testing.T) {
		c := newComputerTools(t)
		id := c.allowed(c.admit(c.token, c.n.id), c.writeCall("back.md"))
		c.exec(`CREATE TEMP TABLE kept_grant AS SELECT * FROM node_workspaces WHERE node_id = ?`, c.n.id)
		endings["the workspace is taken off the computer"](c)
		c.exec(`INSERT INTO node_workspaces SELECT * FROM kept_grant`)
		if c.state(id) != "none" {
			t.Fatalf("the question is %q", c.state(id))
		}
	})
}

func TestEveryLiveChangeRefusesTheClaimTheQuestionAndTheAnswer(t *testing.T) {
	for name, change := range map[string]func(c *computerTools){
		"the turn is stopped":                 endings["the turn is stopped"],
		"the computer is removed":             endings["the computer is removed"],
		"the workspace is taken off":          endings["the workspace is taken off the computer"],
		"the owner is disabled":               endings["the owner is disabled"],
		"the conversation is archived":        endings["the conversation is archived"],
		"others may post in the conversation": func(c *computerTools) { c.addParticipant(c.conv) },
		"the nonce is rotated": func(c *computerTools) {
			c.exec(`UPDATE node_turns SET tools_nonce = ?, tools_seq = 2 WHERE execution = ?`, strings.Repeat("a", 32), c.execution)
		},
		"the clock passes the deadline": func(c *computerTools) {
			c.svc.clock = (&testClock{t: time.UnixMilli(c.row.deadlineAt)}).now
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := newComputerTools(t)
			admit := c.admit(c.token, c.n.id)
			call := c.writeCall("live.md")
			id := c.allowed(admit, call)
			pending := c.ask(admit, c.writeCall("pending.md"))
			change(c)
			w := c.postApproved(admit, call, id)
			if ran(w) {
				t.Fatalf("an Allow ran after the change: %s", w.Body)
			}
			if _, err := admit(context.Background(), "write_doc", json.RawMessage(`{"path":"new.md","space_id":1}`)); err == nil {
				t.Fatal("a new call was admitted")
			}
			if c.count(`SELECT count(*) FROM node_tool_approvals WHERE tool = 'write_doc' AND state = 'pending' AND id <> ?`, pending) != 0 {
				t.Fatal("a new question was made")
			}
			answered := c.answer(pending, true)
			if name != "the nonce is rotated" && name != "others may post in the conversation" && !errors.Is(answered, cliworker.ErrNoPermission) {
				t.Fatalf("an answer was accepted: %v", answered)
			}
		})
	}
}

func TestACapOfPendingQuestionsHoldsPerTurnAndPerPerson(t *testing.T) {
	c := newComputerTools(t)
	admit := c.admit(c.token, c.n.id)
	for i := 0; i < maxPendingPerTurn; i++ {
		c.ask(admit, c.writeCall(fmt.Sprintf("p%d.md", i)))
	}
	w := c.post(admit, c.writeCall("one-too-many.md"))
	if code, _ := structured(w); w.Code != http.StatusOK || code != string(apierr.CodeNodeToolApprovalRefused) {
		t.Fatalf("the ninth question: %d %s", w.Code, w.Body)
	}
	if c.rows(c.execution) != maxPendingPerTurn {
		t.Fatalf("%d rows", c.rows(c.execution))
	}
	if again := c.ask(admit, c.writeCall("p0.md")); !validApprovalID(again) || c.rows(c.execution) != maxPendingPerTurn {
		t.Fatal("an identical call at a full cap was not coalesced")
	}
	var first string
	if err := c.db.QueryRow(`SELECT id FROM node_tool_approvals ORDER BY created_at, id LIMIT 1`).Scan(&first); err != nil {
		t.Fatal(err)
	}
	_ = c.answer(first, false)
	c.ask(admit, c.writeCall("after-deny.md"))

	old := maxPendingPerUser
	maxPendingPerUser = maxPendingPerTurn + 2
	defer func() { maxPendingPerUser = old }()
	second := c.secondTurn("t2")
	sa := second.admit(second.token, second.n.id)
	second.ask(sa, second.writeCall("s0.md"))
	second.ask(sa, second.writeCall("s1.md"))
	if code, _ := structured(second.post(sa, second.writeCall("s2.md"))); code != string(apierr.CodeNodeToolApprovalRefused) {
		t.Fatal("the person's cap did not hold across turns")
	}
	if code, _ := structured(second.post(sa, second.writeCall("s0.md"))); code != string(apierr.CodeNodeToolApproval) {
		t.Fatal("an identical call at the person's cap was not coalesced")
	}
}

func TestATurnKeepsAtMostAHundredAndTwentyEightQuestions(t *testing.T) {
	c := newComputerTools(t)
	admit := c.admit(c.token, c.n.id)
	for i := 0; i < maxQuestionsPerTurn; i++ {
		id := c.ask(admit, c.writeCall(fmt.Sprintf("q%d.md", i)))
		if err := c.answer(id, false); err != nil {
			t.Fatal(err)
		}
	}
	if code, _ := structured(c.post(admit, c.writeCall("last.md"))); code != string(apierr.CodeNodeToolApprovalRefused) {
		t.Fatal("a question past the turn's cap was made")
	}
	second := c.secondTurn("t2")
	second.ask(second.admit(second.token, second.n.id), second.writeCall("own.md"))
}

func TestAQuestionLastsTwentyMinutesOrUntilTheDeadline(t *testing.T) {
	c := newComputerTools(t)
	clock := &testClock{t: time.Now()}
	c.svc.clock = clock.now
	admit := c.admit(c.token, c.n.id)
	early := c.ask(admit, c.writeCall("early.md"))
	got := int64(c.count(`SELECT expires_at - created_at FROM node_tool_approvals WHERE id = ?`, early))
	if got != int64(approvalLife/time.Millisecond) {
		t.Fatalf("lasts %dms", got)
	}
	clock.t = time.UnixMilli(c.row.deadlineAt - 1000)
	late := c.ask(admit, c.writeCall("late.md"))
	if exp := int64(c.count(`SELECT expires_at FROM node_tool_approvals WHERE id = ?`, late)); exp != c.row.deadlineAt {
		t.Fatalf("expires at %d, the deadline is %d", exp, c.row.deadlineAt)
	}
}

func TestACallThatIsNotAnObjectMakesNoQuestion(t *testing.T) {
	c := newComputerTools(t)
	admit := c.admit(c.token, c.n.id)
	for _, args := range []string{`[1]`, `"x"`, `3`} {
		_, err := admit(context.Background(), "write_doc", json.RawMessage(args))
		var refusal *agenttools.Refusal
		if !errors.As(err, &refusal) || refusal.Code != apierr.CodeNodeToolApprovalRefused {
			t.Fatalf("%s: %v", args, err)
		}
	}
	tooMany := map[string]int{}
	for i := 0; i <= maxShownKeys; i++ {
		tooMany[fmt.Sprintf("k%d", i)] = i
	}
	raw, _ := json.Marshal(tooMany)
	if _, err := admit(context.Background(), "write_doc", raw); err == nil || c.rows(c.execution) != 0 {
		t.Fatalf("%v, %d rows", err, c.rows(c.execution))
	}
}

func (c *computerTools) remakeSpace(id int64) {
	c.t.Helper()
	rows, err := c.db.Query(`SELECT name FROM pragma_table_info('spaces') WHERE name <> 'generation'`)
	if err != nil {
		c.t.Fatal(err)
	}
	var columns []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			c.t.Fatal(err)
		}
		columns = append(columns, name)
	}
	_ = rows.Close()
	list := strings.Join(columns, ", ")
	c.exec(`DROP TABLE IF EXISTS kept_space`)
	c.exec(`CREATE TEMP TABLE kept_space AS SELECT * FROM spaces WHERE id = ?`, id)
	c.exec(`DELETE FROM spaces WHERE id = ?`, id)
	c.exec(`INSERT INTO spaces (` + list + `) SELECT ` + list + ` FROM kept_space`)
}

func TestAnAllowIsForTheSpacesAsTheyWere(t *testing.T) {
	c := newComputerTools(t)
	admit := c.admit(c.token, c.n.id)
	call := c.writeCall("space.md")
	id := c.allowed(admit, call)
	c.remakeSpace(c.space)
	if c.runWith(admit, call, id) {
		t.Fatal("an Allow ran on a space that was made again under the same id")
	}
	fresh := c.ask(admit, call)
	if fresh == id || c.state(fresh) != "pending" {
		t.Fatalf("the fresh question is %q", c.state(fresh))
	}
	if err := c.answer(fresh, true); err != nil {
		t.Fatal(err)
	}
	if !c.runWith(admit, call, fresh) {
		t.Fatal("a fresh approval did not run")
	}
}

func TestThePollGivesTheStateOfOnlyThisTurnsQuestions(t *testing.T) {
	c := newComputerTools(t)
	clock := &testClock{t: time.Now()}
	c.svc.clock = clock.now
	admit := c.admit(c.token, c.n.id)
	poll := func(token string, node int64, id string) (string, error) {
		return c.svc.NodeApproval(context.Background(), node, token, id)
	}
	id := c.ask(admit, c.writeCall("poll.md"))
	for _, step := range []struct {
		do   func()
		want string
	}{
		{func() {}, "pending"},
		{func() { _ = c.answer(id, true) }, "allowed"},
		{func() { c.runWith(admit, c.writeCall("poll.md"), id) }, "used"},
	} {
		step.do()
		if got, err := poll(c.token, c.n.id, id); err != nil || got != step.want {
			t.Fatalf("want %q, got %q: %v", step.want, got, err)
		}
	}
	denied := c.ask(admit, c.writeCall("no.md"))
	_ = c.answer(denied, false)
	if got, _ := poll(c.token, c.n.id, denied); got != "denied" {
		t.Fatalf("got %q", got)
	}
	waiting := c.ask(admit, c.writeCall("wait.md"))
	clock.t = clock.t.Add(approvalLife)
	if got, _ := poll(c.token, c.n.id, waiting); got != "expired" {
		t.Fatalf("got %q", got)
	}
	clock.t = time.Now()
	second := c.secondTurn("t2")
	theirs := second.ask(second.admit(second.token, second.n.id), second.writeCall("their.md"))
	other := c.addNode(c.other.id, c.ws, "theirs")
	for name, fn := range map[string]func() (string, error){
		"another turn's question":   func() (string, error) { return poll(c.token, c.n.id, theirs) },
		"an unknown id":             func() (string, error) { return poll(c.token, c.n.id, "na_"+strings.Repeat("0", 32)) },
		"a malformed id":            func() (string, error) { return poll(c.token, c.n.id, "na_zz") },
		"an id of the other prefix": func() (string, error) { return poll(c.token, c.n.id, strings.Replace(id, "na_", "nb_", 1)) },
		"another computer":          func() (string, error) { return poll(c.token, other, id) },
		"a junk token":              func() (string, error) { return poll("ttn1.x", c.n.id, id) },
	} {
		if state, err := fn(); err == nil || state != "" {
			t.Errorf("%s: %q, %v", name, state, err)
		}
	}
	before := c.count(`SELECT total_changes()`)
	_, _ = poll(c.token, c.n.id, id)
	if c.count(`SELECT total_changes()`) != before {
		t.Fatal("a poll wrote")
	}
	endings["the turn is stopped"](c)
	if _, err := poll(c.token, c.n.id, id); err == nil {
		t.Fatal("a poll of an ended turn was answered")
	}
}

func TestTheOwnerSeesAndAnswersOnlyTheirOwnQuestions(t *testing.T) {
	c := newComputerTools(t)
	admit := c.admit(c.token, c.n.id)
	id := c.ask(admit, c.writeCall("mine.md"))
	qs, err := c.svc.Questions(context.Background(), c.owner.id, c.conv)
	if err != nil || len(qs) != 1 || qs[0].ID != id || qs[0].Tool != "write_doc" || qs[0].Turn != c.execution ||
		qs[0].CLI != cliworker.Claude || !strings.Contains(qs[0].Input, `"mine.md"`) || qs[0].AskedAt.IsZero() {
		t.Fatalf("questions %+v: %v", qs, err)
	}
	if !toolapproval.IsComputerID(id) || toolapproval.IsID(id) {
		t.Fatalf("the id %s of a computer's question is not told from the others", id)
	}
	if theirs, err := c.svc.Questions(context.Background(), c.other.id, c.conv); err != nil || len(theirs) != 0 {
		t.Fatalf("another person sees %+v: %v", theirs, err)
	}
	sibling := c.conversation(c.owner)
	if elsewhere, err := c.svc.Questions(context.Background(), c.owner.id, sibling); err != nil || len(elsewhere) != 0 {
		t.Fatalf("another conversation shows %+v: %v", elsewhere, err)
	}
	for name, ask := range map[string]func() error{
		"another person":       func() error { return c.svc.Answer(context.Background(), c.other.id, c.conv, id, true) },
		"another conversation": func() error { return c.svc.Answer(context.Background(), c.owner.id, sibling, id, true) },
	} {
		if err := ask(); !errors.Is(err, cliworker.ErrNoPermission) || c.state(id) != "pending" {
			t.Errorf("%s: %v, %q", name, err, c.state(id))
		}
	}
	if err := c.svc.Answer(context.Background(), c.owner.id, c.conv, "na_nonsense", true); !errors.Is(err, cliworker.ErrNoPermission) {
		t.Fatalf("a malformed server id: %v", err)
	}
}

type recordingWorker struct {
	userWorker
	asked   []cliworker.PermissionRequest
	answers []string
}

func (r *recordingWorker) Permissions(context.Context, int64, int64) ([]cliworker.PermissionRequest, error) {
	return r.asked, nil
}

func (r *recordingWorker) Answer(_ context.Context, _, _ int64, id string, _ bool) error {
	r.answers = append(r.answers, id)
	return cliworker.ErrNoPermission
}

func TestTheServersIDsAreNeverTheWorkersAndTheWorkersNeverTheServers(t *testing.T) {
	c := newComputerTools(t)
	admit := c.admit(c.token, c.n.id)
	id := c.ask(admit, c.writeCall("ns.md"))
	worker := &recordingWorker{userWorker: c.svc.worker, asked: []cliworker.PermissionRequest{
		{ID: id, Tool: "the worker's lookalike"}, {ID: "na_other", Tool: "a reserved prefix"}, {ID: "plain", Tool: "its own"},
	}}
	c.svc.worker = worker
	qs, err := c.svc.Questions(context.Background(), c.owner.id, c.conv)
	if err != nil || len(qs) != 2 {
		t.Fatalf("questions %+v: %v", qs, err)
	}
	tools := map[string]string{}
	for _, q := range qs {
		tools[q.ID] = q.Tool
	}
	if tools["plain"] != "its own" || tools[id] != "write_doc" {
		t.Fatalf("questions %+v", tools)
	}
	if err := c.answer(id, true); err != nil || len(worker.answers) != 0 {
		t.Fatalf("a server id went to the worker: %v %v", err, worker.answers)
	}
	if err := c.answer("plain", true); !errors.Is(err, cliworker.ErrNoPermission) || c.state(id) != "allowed" {
		t.Fatalf("%v, %q", err, c.state(id))
	}
	if len(worker.answers) != 1 || worker.answers[0] != "plain" {
		t.Fatalf("the worker was asked %v", worker.answers)
	}
}

func TestARacedAllowAndDenyAreOneTransition(t *testing.T) {
	c := newComputerTools(t)
	id := c.ask(c.admit(c.token, c.n.id), c.writeCall("race.md"))
	var wg sync.WaitGroup
	results := make([]error, 8)
	start := make(chan struct{})
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			results[i] = c.answer(id, i%2 == 0)
		}()
	}
	close(start)
	wg.Wait()
	accepted := 0
	for _, err := range results {
		if err == nil {
			accepted++
		}
	}
	if accepted != 1 {
		t.Fatalf("%d answers were accepted: %v", accepted, results)
	}
}

func TestAHangingComputerDoesNotHideTheServersQuestions(t *testing.T) {
	e := newTurnEnv(t)
	n, conv := askingNode(t, e)
	finish := e.askingTurn(n, conv)
	defer finish()
	questionOf(t, e, e.owner.id, conv)
	release := make(chan struct{})
	defer close(release)
	n.mu.Lock()
	n.enter = func(r *http.Request) {
		if strings.Contains(r.URL.Path, "permissions") {
			<-release
		}
	}
	n.mu.Unlock()
	old := nodeQuestionWindow
	nodeQuestionWindow = 100 * time.Millisecond
	defer func() { nodeQuestionWindow = old }()
	if _, err := e.db.Exec(`INSERT INTO node_tool_approvals (id, execution, user_id, conversation_id, tool, args_hash, targets, summary, state, created_at, expires_at)
		SELECT 'na_' || lower(hex(randomblob(16))), execution, user_id, conversation_id, 'write_doc', lower(hex(randomblob(32))), '', 'path: "x"', 'pending', ?, ?
		FROM node_turns WHERE conversation_id = ? AND ended_at IS NULL`, time.Now().UnixMilli(), time.Now().Add(time.Minute).UnixMilli(), conv); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	qs, err := e.svc.Questions(context.Background(), e.owner.id, conv)
	if err != nil || time.Since(started) > 5*time.Second {
		t.Fatalf("%v after %v", err, time.Since(started))
	}
	ctx, cancel := context.WithTimeout(t.Context(), nodeQuestionWindow/2)
	defer cancel()
	partial, whole, err := e.svc.QuestionsRead(ctx, e.owner.id, conv)
	if err != nil || whole || len(partial) != 1 || partial[0].Tool != "write_doc" {
		t.Fatalf("local approvals when the computer exhausts the read deadline: %+v, %v, %v", partial, whole, err)
	}
	found := false
	for _, q := range qs {
		found = found || q.Tool == "write_doc"
	}
	if !found {
		t.Fatalf("the server's question is not in %+v", qs)
	}
}

func TestAHangingComputerDoesNotHideAnotherComputersQuestion(t *testing.T) {
	e := newTurnEnv(t)
	conv := e.conversation(e.owner)
	slow := e.realNode(e.owner.id, clitest.Scenario{})
	first := e.accountOnNode(slow, "claude", cliworker.Claude, 1)
	e.openNodeTurn(e.owner.id, e.ws, conv, slow.id, first, fmtID(conv, "first"))
	fast := e.realNode(e.owner.id, clitest.Scenario{})
	second := e.accountOnNode(fast, "codex", cliworker.Codex, 1)
	turn := fmtID(conv, "second")
	e.openNodeTurn(e.owner.id, e.ws, conv, fast.id, second, turn)
	release := make(chan struct{})
	defer close(release)
	slow.mu.Lock()
	slow.enter = func(r *http.Request) {
		if r.URL.Path == "/permissions" {
			<-release
		}
	}
	slow.mu.Unlock()
	fast.mu.Lock()
	fast.tamper = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path != "/permissions" {
			return false
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(cliworker.NodePermissionList{Requests: []cliworker.PermissionRequest{
			{ID: "other", Turn: fmtID(conv, "first")},
			{ID: "waiting", Turn: turn},
		}})
		return true
	}
	fast.mu.Unlock()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	got, whole, err := e.svc.QuestionsRead(ctx, e.owner.id, conv)
	if err != nil || whole || len(got) != 1 || got[0].ID != "waiting" || slow.count(http.MethodGet, "/permissions") != 1 {
		t.Fatalf("questions with a stalled computer: %+v, whole %v, err %v", got, whole, err)
	}
}
