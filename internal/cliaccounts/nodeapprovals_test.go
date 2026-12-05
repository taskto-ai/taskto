//go:build unix

package cliaccounts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/cliworker"
)

func (c *computerTools) postApproved(admit NodeAdmit, body, approval string) *httptest.ResponseRecorder {
	c.t.Helper()
	r := httptest.NewRequest(http.MethodPost, "/node/mcp", strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	if approval != "" {
		r.Header.Set("X-Taskto-Approval", approval)
	}
	w := httptest.NewRecorder()
	c.mcp.Bind(admit).ServeHTTP(w, r)
	return w
}

func structured(w *httptest.ResponseRecorder) (code, approval string) {
	var out struct {
		Result struct {
			Structured struct {
				Code     string `json:"code"`
				Approval string `json:"approval"`
			} `json:"structuredContent"`
		} `json:"result"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return out.Result.Structured.Code, out.Result.Structured.Approval
}

func (c *computerTools) ask(admit NodeAdmit, body string) string {
	c.t.Helper()
	w := c.post(admit, body)
	code, id := structured(w)
	if w.Code != http.StatusConflict || code != string(apierr.CodeNodeToolApproval) || !validApprovalID(id) {
		c.t.Fatalf("a change under ask: %d %s", w.Code, w.Body)
	}
	return id
}

func validApprovalID(id string) bool {
	if len(id) != 35 || id[:3] != "na_" {
		return false
	}
	for _, r := range id[3:] {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

func (c *computerTools) answer(id string, allow bool) error {
	return c.svc.Answer(context.Background(), c.owner.id, c.conv, id, allow)
}

func (c *computerTools) state(id string) string {
	c.t.Helper()
	var state string
	if err := c.db.QueryRow(`SELECT state FROM node_tool_approvals WHERE id = ?`, id).Scan(&state); err != nil {
		return "none"
	}
	return state
}

func (c *computerTools) count(query string, args ...any) int {
	c.t.Helper()
	var n int
	if err := c.db.QueryRow(query, args...).Scan(&n); err != nil {
		c.t.Fatal(err)
	}
	return n
}

func (c *computerTools) rows(execution string) int {
	return c.count(`SELECT count(*) FROM node_tool_approvals WHERE execution = ?`, execution)
}

func (c *computerTools) runWith(admit NodeAdmit, call, approval string) bool {
	c.t.Helper()
	return ran(c.postApproved(admit, call, approval))
}

func TestNodeMCPNeverRunsAChangeWithoutTheOwnersAllow(t *testing.T) {
	c := newComputerTools(t)
	admit := c.admit(c.token, c.n.id)
	call := c.writeCall("approved.md")
	id := c.ask(admit, call)
	if c.state(id) != "pending" || c.rows(c.execution) != 1 {
		t.Fatalf("the question is %q with %d rows", c.state(id), c.rows(c.execution))
	}
	if r := c.post(admit, c.readCall("approved.md")); ran(r) {
		t.Fatalf("a refused change left a document: %s", r.Body)
	}
	if id2 := c.ask(admit, call); id2 != id || c.rows(c.execution) != 1 {
		t.Fatalf("an identical call made %q (not %q), %d rows", id2, id, c.rows(c.execution))
	}
	if c.runWith(admit, call, id) {
		t.Fatal("a call ran on a question nobody answered")
	}
	if err := c.answer(id, true); err != nil {
		t.Fatal(err)
	}
	if c.runWith(admit, c.writeCall("another.md"), id) {
		t.Fatal("an Allow ran another call")
	}
	if !c.runWith(admit, call, id) {
		t.Fatal("the allowed call did not run")
	}
	if r := c.post(admit, c.readCall("approved.md")); !ran(r) {
		t.Fatalf("the allowed change is not there: %s", r.Body)
	}
	w := c.postApproved(admit, call, id)
	if code, _ := structured(w); ran(w) || code != string(apierr.CodeNodeToolApprovalRefused) {
		t.Fatalf("the same approval a second time: %d %s", w.Code, w.Body)
	}
	if c.state(id) != "used" {
		t.Fatalf("state %q", c.state(id))
	}
}

func TestAReadOnlyToolIsNotTurnedIntoAQuestion(t *testing.T) {
	c := newComputerTools(t)
	admit := c.admit(c.token, c.n.id)
	for i := 0; i < 3; i++ {
		if !ran(c.post(admit, listSpacesCall())) {
			t.Fatal("a read-only tool did not run")
		}
	}
	if c.rows(c.execution) != 0 {
		t.Fatalf("%d questions for read-only calls", c.rows(c.execution))
	}
	id := c.ask(admit, c.writeCall("x.md"))
	if !c.runWith(admit, listSpacesCall(), id) || c.state(id) != "pending" {
		t.Fatalf("a header on a read-only call changed the question to %q", c.state(id))
	}
}

func TestDenyAndAnUnansweredQuestionRunNothing(t *testing.T) {
	c := newComputerTools(t)
	admit := c.admit(c.token, c.n.id)
	call := c.writeCall("denied.md")
	id := c.ask(admit, call)
	if err := c.answer(id, false); err != nil {
		t.Fatal(err)
	}
	if err := c.answer(id, true); !errors.Is(err, cliworker.ErrNoPermission) {
		t.Fatalf("an answered question was answered again: %v", err)
	}
	if c.runWith(admit, call, id) || c.state(id) != "denied" {
		t.Fatalf("a denied call ran or changed to %q", c.state(id))
	}
	if again := c.ask(admit, call); again == id {
		t.Fatal("a denied question was reused")
	}
}

func TestAnAllowRunsExactlyOneCallEvenWhenRaced(t *testing.T) {
	c := newComputerTools(t)
	admit := c.admit(c.token, c.n.id)
	call := c.writeCall("raced.md")
	var args json.RawMessage
	var envelope struct {
		Params struct {
			Arguments json.RawMessage `json:"arguments"`
		} `json:"params"`
	}
	if err := json.Unmarshal([]byte(call), &envelope); err != nil {
		t.Fatal(err)
	}
	args, err := canonicalForTest(envelope.Params.Arguments)
	if err != nil {
		t.Fatal(err)
	}
	askCtx := context.Background()
	_, err = admit(askCtx, "write_doc", args)
	var refusal *agenttools.Refusal
	if !errors.As(err, &refusal) || refusal.Code != apierr.CodeNodeToolApproval {
		t.Fatalf("the first call: %v", err)
	}
	id, _ := refusal.Params["approval"].(string)
	if err := c.answer(id, true); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	start := make(chan struct{})
	var mu sync.Mutex
	admitted := 0
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if _, err := admit(agenttools.WithApproval(context.Background(), id), "write_doc", args); err == nil {
				mu.Lock()
				admitted++
				mu.Unlock()
			}
		}()
	}
	close(start)
	wg.Wait()
	if admitted != 1 {
		t.Fatalf("%d calls were admitted on one Allow", admitted)
	}
}

func canonicalForTest(raw json.RawMessage) (json.RawMessage, error) {
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	return json.Marshal(v)
}

func TestAnApprovalIsClaimedOnlyForTheCallItWasGivenFor(t *testing.T) {
	c := newComputerTools(t)
	admit := c.admit(c.token, c.n.id)
	call := c.writeCall("exact.md")
	c.ask(admit, call)
	var id string
	if err := c.db.QueryRow(`SELECT id FROM node_tool_approvals`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if err := c.answer(id, true); err != nil {
		t.Fatal(err)
	}
	args := json.RawMessage(`{"content":"# From the computer\n","path":"exact.md","space_id":` + fmt.Sprint(c.space) + `}`)
	claims := nodeToolsClaims{Node: c.n.id, Execution: c.execution, User: c.owner.id, Workspace: c.ws, Conversation: c.conv,
		Identity: c.identity(c.owner.id), Nonce: c.row.nonce, Deadline: c.row.deadlineAt}
	hash := approvalHash("write_doc", args)
	targets, _ := approvalTargets(context.Background(), c.db, mustObject(t, args))
	now := time.Now().UnixMilli()
	violations := map[string]func(*nodeToolsClaims, *string, *string, *string, *int64){
		"another tool": func(_ *nodeToolsClaims, name, _, _ *string, _ *int64) { *name = "delete_doc" },
		"another hash": func(_ *nodeToolsClaims, _, h, _ *string, _ *int64) {
			*h = approvalHash("write_doc", json.RawMessage(`{}`))
		},
		"other targets":        func(_ *nodeToolsClaims, _, _, tg *string, _ *int64) { *tg += ";space_id=9:9" },
		"another person":       func(k *nodeToolsClaims, _, _, _ *string, _ *int64) { k.User = c.other.id },
		"another conversation": func(k *nodeToolsClaims, _, _, _ *string, _ *int64) { k.Conversation++ },
		"another execution":    func(k *nodeToolsClaims, _, _, _ *string, _ *int64) { k.Execution = fmtID(c.conv, "t2") },
		"another nonce":        func(k *nodeToolsClaims, _, _, _ *string, _ *int64) { k.Nonce = strings.Repeat("0", 32) },
		"after it expired": func(_ *nodeToolsClaims, _, _, _ *string, n *int64) {
			*n = int64(c.count(`SELECT expires_at FROM node_tool_approvals WHERE id = ?`, id)) + 1
		},
	}
	for name, violate := range violations {
		t.Run(name, func(t *testing.T) {
			k, tool, h, tg, at := claims, "write_doc", hash, targets, now
			violate(&k, &tool, &h, &tg, &at)
			tx, err := c.db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			if err := claimApproval(context.Background(), tx, k, id, tool, h, tg, at); !errors.Is(err, errApprovalNotValid) {
				t.Fatalf("the claim was not refused: %v", err)
			}
		})
	}
	for _, state := range []string{"pending", "denied", "used", "expired"} {
		t.Run("a "+state+" question", func(t *testing.T) {
			path := state + ".md"
			call := c.writeCall(path)
			id := c.ask(admit, call)
			switch state {
			case "denied":
				_ = c.answer(id, false)
			case "used":
				_ = c.answer(id, true)
				if !c.runWith(admit, call, id) {
					t.Fatal("the call did not run")
				}
			case "expired":
				c.exec(`UPDATE node_tool_approvals SET state = 'expired' WHERE id = ?`, id)
			}
			own := json.RawMessage(`{"content":"# From the computer\n","path":"` + path + `","space_id":` + fmt.Sprint(c.space) + `}`)
			tx, err := c.db.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback() }()
			if err := claimApproval(context.Background(), tx, claims, id, "write_doc", approvalHash("write_doc", own), targets, now); !errors.Is(err, errApprovalNotValid) {
				t.Fatalf("the claim was not refused: %v", err)
			}
		})
	}
}

func mustObject(t *testing.T, args json.RawMessage) map[string]json.RawMessage {
	t.Helper()
	object, ok := argumentObject(args)
	if !ok {
		t.Fatal("not an object")
	}
	return object
}
