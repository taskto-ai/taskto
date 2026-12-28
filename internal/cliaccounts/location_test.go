//go:build unix

package cliaccounts

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/conversations"
)

type fakeNodes map[int64]bool

func (f fakeNodes) Online(node int64) bool { return f[node] }

func (f fakeNodes) AsksAlways(int64) bool { return false }

type hookWorker struct {
	userWorker
	onLogout func()
	calls    atomic.Int32
	checked  atomic.Int32
	turns    atomic.Int32
	specs    chan cliworker.TurnSpec
	hold     chan struct{}
	startErr error

	infoMu       sync.Mutex
	info         *cliworker.LoginInfo
	afterStart   *cliworker.LoginInfo
	startHold    chan struct{}
	startEntered chan struct{}
	status       *cliworker.AuthStatus
	onStatus     func()
	unavailable  bool
	loginErr     error
	attached     bool
	lostReply    bool
	onStart      func()
	onCheck      func()
}

func (h *hookWorker) setInfo(info *cliworker.LoginInfo) {
	h.infoMu.Lock()
	defer h.infoMu.Unlock()
	h.info = info
}

func (h *hookWorker) availabilityMap(ctx context.Context) (map[cliworker.CLI]bool, error) {
	h.checked.Add(1)
	if h.onCheck != nil {
		h.onCheck()
	}
	if h.unavailable {
		return map[cliworker.CLI]bool{}, nil
	}
	return h.userWorker.availabilityMap(ctx)
}

func (h *hookWorker) StartLogin(user int64, cli cliworker.CLI, slot cliworker.Slot) (cliworker.LoginInfo, error) {
	if cli == cliworker.Claude {
		h.calls.Add(1)
	}
	if h.startEntered != nil {
		close(h.startEntered)
	}
	if h.startHold != nil {
		<-h.startHold
	}
	if h.afterStart != nil {
		h.setInfo(h.afterStart)
		return *h.afterStart, nil
	}
	return h.userWorker.StartLogin(user, cli, slot)
}

func (h *hookWorker) LoginInfo(user int64, cli cliworker.CLI, slot cliworker.Slot) (cliworker.LoginInfo, bool, error) {
	if cli == cliworker.Claude {
		h.calls.Add(1)
		if h.loginErr != nil {
			return cliworker.LoginInfo{}, false, h.loginErr
		}
		h.infoMu.Lock()
		defer h.infoMu.Unlock()
		if h.info != nil {
			return *h.info, true, nil
		}
	}
	return h.userWorker.LoginInfo(user, cli, slot)
}

func (h *hookWorker) SubmitLoginCode(user int64, cli cliworker.CLI, slot cliworker.Slot, code string) error {
	if cli == cliworker.Claude {
		h.calls.Add(1)
	}
	return h.userWorker.SubmitLoginCode(user, cli, slot, code)
}

func (h *hookWorker) Status(ctx context.Context, user int64, cli cliworker.CLI, slot cliworker.Slot) (cliworker.AuthStatus, error) {
	if cli == cliworker.Claude {
		h.calls.Add(1)
		if h.onStatus != nil {
			h.onStatus()
		}
		if h.status != nil {
			return *h.status, nil
		}
	}
	return h.userWorker.Status(ctx, user, cli, slot)
}

func (h *hookWorker) Logout(ctx context.Context, user int64, cli cliworker.CLI, slot cliworker.Slot) error {
	if cli == cliworker.Claude {
		h.calls.Add(1)
	}
	if h.onLogout != nil {
		h.onLogout()
	}
	return h.userWorker.Logout(ctx, user, cli, slot)
}

func (h *hookWorker) StartTurn(spec cliworker.TurnSpec) (Turn, bool, error) {
	h.turns.Add(1)
	if h.specs != nil {
		h.specs <- spec
	}
	if h.hold != nil {
		<-h.hold
	}
	if h.startErr != nil {
		return nil, false, h.startErr
	}
	if h.onStart != nil {
		h.onStart()
	}
	turn, attached, err := h.userWorker.StartTurn(spec)
	if h.lostReply && err == nil {
		return nil, false, errors.New("the reply was lost")
	}
	return turn, attached || h.attached, err
}

func (e *env) hooked() *hookWorker {
	e.t.Helper()
	h := &hookWorker{userWorker: e.svc.worker}
	e.svc.worker = h
	return h
}

func (e *env) addAccount(user int64, cli cliworker.CLI, slot int, state string) row {
	e.t.Helper()
	if _, err := e.db.Exec(`INSERT INTO cli_accounts (user_id, cli, slot, state, auth_method, limits, limits_at)
		VALUES (?, ?, ?, ?, 'claude.ai', '[{"window":"five_hour"}]', '2026-01-01T00:00:00Z')`, user, string(cli), slot, state); err != nil {
		e.t.Fatal(err)
	}
	return e.rowOf(user, cli, slot)
}

func (e *env) rowOf(user int64, cli cliworker.CLI, slot int) row {
	e.t.Helper()
	r, err := scanRow(e.db.QueryRow(`SELECT `+rowColumns+` FROM cli_accounts WHERE user_id = ? AND cli = ? AND slot = ?`, user, string(cli), slot))
	if err != nil {
		e.t.Fatal(err)
	}
	return r
}

func (e *env) hasRow(user int64, cli cliworker.CLI, slot int) bool {
	e.t.Helper()
	var n int
	if err := e.db.QueryRow(`SELECT count(*) FROM cli_accounts WHERE user_id = ? AND cli = ? AND slot = ?`, user, string(cli), slot).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n == 1
}

func (e *env) addNode(user, workspace int64, name string) int64 {
	e.t.Helper()
	var id int64
	err := e.db.QueryRow(`INSERT INTO nodes (user_id, identity, credential_hash, name, os, version, address, phrase, expires_at, confirmed_at)
		VALUES (?, (SELECT cli_identity FROM users WHERE id = ?), randomblob(16), ?, 'linux', 'v1', 'a', 'p', 1, 1) RETURNING id`, user, user, name).Scan(&id)
	if err != nil {
		e.t.Fatal(err)
	}
	if workspace != 0 {
		if _, err := e.db.Exec(`INSERT INTO node_workspaces (node_id, workspace_id, user_id) VALUES (?, ?, ?)`, id, workspace, user); err != nil {
			e.t.Fatal(err)
		}
	}
	return id
}

func (e *env) openNodeTurn(user, workspace, conversation, node int64, r row, id string) {
	e.t.Helper()
	now := time.Now().UnixMilli()
	_, err := e.db.Exec(`INSERT INTO node_turns (execution, turn_id, node_id, user_id, workspace_id, conversation_id, account_id, generation, cli, slot,
		started_at, deadline_at, tools_nonce) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, id, node, user, workspace, conversation, r.id, r.generation, string(r.ref.cli), r.ref.number(), now, now+30*60*1000, strings.Repeat("n", 24))
	if err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) endKind(execution string) string {
	e.t.Helper()
	var kind sql.NullString
	if err := e.db.QueryRow(`SELECT end_kind FROM node_turns WHERE execution = ?`, execution).Scan(&kind); err != nil {
		e.t.Fatal(err)
	}
	return kind.String
}

func (e *env) locationEvents() []string {
	e.t.Helper()
	rows, err := e.db.Query(`SELECT actor_id || ' ' || target_type || ' ' || target_id || ' ' || details FROM audit_events WHERE action = ? ORDER BY id`, audit.CLIAccountLocationChanged)
	if err != nil {
		e.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			e.t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

func (c *client) patch(id string, body any) *httptest.ResponseRecorder {
	c.e.t.Helper()
	return c.do(http.MethodPatch, base+"/"+id, body)
}

func (c *client) patchRaw(id, body string) *httptest.ResponseRecorder {
	c.e.t.Helper()
	r := httptest.NewRequest(http.MethodPatch, base+"/"+id, strings.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Sec-Fetch-Site", "same-origin")
	r.AddCookie(c.cookie)
	rec := httptest.NewRecorder()
	c.e.h.ServeHTTP(rec, r)
	return rec
}

func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	return decode[struct {
		Code string `json:"code"`
	}](t, rec).Code
}

func TestAccountLocationOnlyToOwnLiveNode(t *testing.T) {
	e := newTurnEnv(t)
	own := e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	foreign := e.addNode(e.other.id, e.ws, "theirs")
	unconfirmed := e.addNode(e.owner.id, e.ws, "unconfirmed")
	removed := e.addNode(e.owner.id, e.ws, "removed")
	ungranted := e.addNode(e.owner.id, 0, "ungranted")
	if _, err := e.db.Exec(`UPDATE nodes SET confirmed_at = NULL WHERE id = ?`, unconfirmed); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`UPDATE nodes SET removed_at = 5 WHERE id = ?`, removed); err != nil {
		t.Fatal(err)
	}
	stale := e.addNode(e.owner.id, e.ws, "stale identity")
	if _, err := e.db.Exec(`UPDATE nodes SET identity = 'someone-else' WHERE id = ?`, stale); err != nil {
		t.Fatal(err)
	}
	for name, id := range map[string]int64{
		"another person's computer": foreign, "an unconfirmed computer": unconfirmed, "a removed computer": removed,
		"a computer with no workspace": ungranted, "a computer with another identity": stale, "an unknown computer": 9999, "zero": 0,
	} {
		t.Run(name, func(t *testing.T) {
			rec := e.owner.patch("claude", map[string]any{"node_id": id})
			expect(t, rec, http.StatusNotFound)
			if got := errorCode(t, rec); got != string(apierr.CodeNotFound) {
				t.Fatalf("code = %s", got)
			}
			if now := e.rowOf(e.owner.id, cliworker.Claude, 1); now.node != 0 || now.state != Connected || now.generation != own.generation {
				t.Fatalf("a refused request changed the account: %+v", now)
			}
		})
	}
	if events := e.locationEvents(); len(events) != 0 {
		t.Fatalf("refused requests were recorded: %v", events)
	}
}

func TestAccountLocationIsTheCallersOwnAccount(t *testing.T) {
	e := newTurnEnv(t)
	mine := e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	theirNode := e.addNode(e.other.id, e.ws, "theirs")
	ownerNode := e.addNode(e.owner.id, e.ws, "mine")

	rec := e.other.patch("claude", map[string]any{"node_id": ownerNode})
	expect(t, rec, http.StatusNotFound)
	if got := errorCode(t, rec); got != string(apierr.CodeCLIAccountNotConnected) {
		t.Fatalf("code = %s", got)
	}
	if now := e.rowOf(e.owner.id, cliworker.Claude, 1); now.node != 0 || now.generation != mine.generation {
		t.Fatalf("another person's request reached the owner's account: %+v", now)
	}

	theirs := e.addAccount(e.other.id, cliworker.Claude, 1, "connected")
	expect(t, e.other.patch("claude", map[string]any{"node_id": theirNode}), http.StatusOK)
	if now := e.rowOf(e.owner.id, cliworker.Claude, 1); now.node != 0 || now.generation != mine.generation {
		t.Fatalf("the owner's account changed with another person's: %+v", now)
	}
	if now := e.rowOf(e.other.id, cliworker.Claude, 1); now.node != theirNode || now.generation == theirs.generation {
		t.Fatalf("the caller's own account did not move: %+v", now)
	}
	if rec := e.other.patch("claude", map[string]any{"node_id": ownerNode}); rec.Code != http.StatusNotFound {
		t.Fatalf("moving to the owner's computer: status %d", rec.Code)
	}
}

func TestAMoveIsOneTransactionWithItsAuditAndEndsOpenTurns(t *testing.T) {
	e := newTurnEnv(t)
	e.svc.SetNodes(fakeNodes{})
	before := e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	node := e.addNode(e.owner.id, e.ws, "Laptop")
	conv := e.conversation(e.owner)
	e.svc.SetNodes(fakeNodes{node: true})

	rec := e.owner.patch("claude", map[string]any{"node_id": node})
	expect(t, rec, http.StatusOK)
	got := decode[Account](t, rec)
	if got.NodeID == nil || *got.NodeID != node || got.NodeName != "Laptop" || !got.NodeOnline {
		t.Fatalf("account = %+v", got)
	}
	if got.State != Reconnect || got.AuthMethod != "" || got.LimitsAt != nil || len(got.Limits) != 0 || got.Login != nil {
		t.Fatalf("a move kept the old login's facts: %+v", got)
	}
	now := e.rowOf(e.owner.id, cliworker.Claude, 1)
	if now.node != node || now.generation == before.generation || now.id != before.id {
		t.Fatalf("row = %+v", now)
	}
	want := fmt.Sprintf(`%d user %d {"cli":"claude","node":true,"slot":1}`, e.owner.id, e.owner.id)
	if events := e.locationEvents(); len(events) != 1 || events[0] != want {
		t.Fatalf("events = %v, want %s", events, want)
	}

	e.openNodeTurn(e.owner.id, e.ws, conv, node, now, "t-move")
	e.svc.SetNodes(fakeNodes{})
	expect(t, e.owner.patch("claude", map[string]any{"node_id": nil}), http.StatusOK)
	if k := e.endKind("t-move"); k != "revoked" {
		t.Fatalf("the open turn of a moved account ended as %q", k)
	}
	back := decode[Account](t, e.owner.patch("claude", map[string]any{"label": "x"}))
	if back.NodeID != nil || back.NodeName != "" || back.NodeOnline {
		t.Fatalf("an account back on the server shows a computer: %+v", back)
	}
	if events := e.locationEvents(); len(events) != 2 || !strings.Contains(events[1], `"node":false`) {
		t.Fatalf("events = %v", events)
	}
}

func TestAFailedAuditLeavesTheMoveUndone(t *testing.T) {
	e := newTurnEnv(t)
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	node := e.addNode(e.owner.id, e.ws, "Laptop")
	conv := e.conversation(e.owner)
	expect(t, e.owner.patch("claude", map[string]any{"node_id": node}), http.StatusOK)
	placed := e.rowOf(e.owner.id, cliworker.Claude, 1)
	e.openNodeTurn(e.owner.id, e.ws, conv, node, placed, "t-fail")
	e.failAudit()
	rec := e.owner.patch("claude", map[string]any{"node_id": nil, "label": "Moved"})
	expect(t, rec, http.StatusInternalServerError)
	now := e.rowOf(e.owner.id, cliworker.Claude, 1)
	if now.node != node || now.state != Reconnect || now.label != "" || now.generation != placed.generation {
		t.Fatalf("a failed audit left a half-made move: %+v", now)
	}
	if k := e.endKind("t-fail"); k != "" {
		t.Fatalf("a failed move ended the turn as %q", k)
	}
}

func TestALabelOrTheSameNodeChangesNoPlacement(t *testing.T) {
	e := newTurnEnv(t)
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	node := e.addNode(e.owner.id, e.ws, "Laptop")
	conv := e.conversation(e.owner)
	expect(t, e.owner.patch("claude", map[string]any{"node_id": node}), http.StatusOK)
	placed := e.rowOf(e.owner.id, cliworker.Claude, 1)
	if _, err := e.db.Exec(`UPDATE cli_accounts SET state = 'connected', auth_method = 'chatgpt' WHERE id = ?`, placed.id); err != nil {
		t.Fatal(err)
	}
	e.openNodeTurn(e.owner.id, e.ws, conv, node, e.rowOf(e.owner.id, cliworker.Claude, 1), "t-same")

	for name, body := range map[string]map[string]any{
		"the same node": {"node_id": node}, "the same node and a label": {"node_id": node, "label": "Work"}, "a label": {"label": "Work"},
	} {
		expect(t, e.owner.patch("claude", body), http.StatusOK)
		now := e.rowOf(e.owner.id, cliworker.Claude, 1)
		if now.generation != placed.generation || now.state != Connected || now.authMethod != "chatgpt" || now.node != node {
			t.Fatalf("%s changed the placement: %+v", name, now)
		}
		if k := e.endKind("t-same"); k != "" {
			t.Fatalf("%s ended the turn as %q", name, k)
		}
	}
	if now := e.rowOf(e.owner.id, cliworker.Claude, 1); now.label != "Work" {
		t.Fatalf("label = %q", now.label)
	}
	if events := e.locationEvents(); len(events) != 1 {
		t.Fatalf("events = %v: only the real move is recorded", events)
	}
}

func TestPatchBodiesAreStrict(t *testing.T) {
	e := newTurnEnv(t)
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	node := e.addNode(e.owner.id, e.ws, "Laptop")
	for name, body := range map[string]string{
		"a string":            `{"node_id":"1"}`,
		"a float":             `{"node_id":1.5}`,
		"a bool":              `{"node_id":true}`,
		"a case variant":      `{"Node_ID":null}`,
		"a repeated name":     `{"node_id":null,"node_id":null}`,
		"a repeated label":    `{"label":"a","label":"b"}`,
		"an unknown field":    `{"node":1}`,
		"nothing":             `{}`,
		"a label of a number": `{"label":5}`,
		"trailing data":       `{"label":"a"} {}`,
	} {
		t.Run(name, func(t *testing.T) {
			rec := e.owner.patchRaw("claude", body)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
			}
		})
	}
	if now := e.rowOf(e.owner.id, cliworker.Claude, 1); now.node != 0 || now.label != "" {
		t.Fatalf("a refused body changed the account: %+v", now)
	}
	expect(t, e.owner.patchRaw("claude", fmt.Sprintf(`{"node_id":%d}`, node)), http.StatusOK)
	expect(t, e.owner.patchRaw("claude", `{"node_id":null}`), http.StatusOK)
	expect(t, e.owner.patchRaw("claude", `{"label":""}`), http.StatusOK)
}

func TestTheListShowsOnlyTheCallersOwnLiveComputer(t *testing.T) {
	e := newTurnEnv(t)
	e.svc.SetNodes(fakeNodes{})
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	e.addAccount(e.owner.id, cliworker.Codex, 1, "connected")
	own := e.addNode(e.owner.id, e.ws, "Laptop")
	foreign := e.addNode(e.other.id, e.ws, "Their secret name")
	expect(t, e.owner.patch("claude", map[string]any{"node_id": own}), http.StatusOK)
	expect(t, e.owner.patch("codex", map[string]any{"node_id": own}), http.StatusOK)

	a := e.owner.account(cliworker.Claude)
	if a.NodeID == nil || *a.NodeID != own || a.NodeName != "Laptop" || a.NodeOnline {
		t.Fatalf("offline computer: %+v", a)
	}
	e.svc.SetNodes(fakeNodes{own: true})
	if a := e.owner.account(cliworker.Claude); !a.NodeOnline {
		t.Fatal("an online computer is shown offline")
	}

	if _, err := e.db.Exec(`DROP TRIGGER cli_accounts_node_update`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`UPDATE cli_accounts SET node_id = ? WHERE user_id = ? AND cli = 'claude'`, foreign, e.owner.id); err != nil {
		t.Fatal(err)
	}
	e.svc.SetNodes(fakeNodes{foreign: true})
	got := e.owner.account(cliworker.Claude)
	if got.NodeID != nil || got.NodeName != "" || got.NodeOnline {
		t.Fatalf("another person's computer was shown: %+v", got)
	}
	if _, err := e.db.Exec(`UPDATE nodes SET removed_at = 9 WHERE id = ?`, own); err != nil {
		t.Fatal(err)
	}
	if got := e.owner.account(cliworker.Codex); got.NodeID != nil || got.NodeName != "" || got.NodeOnline {
		t.Fatalf("a removed computer was shown: %+v", got)
	}
	if _, err := e.db.Exec(`UPDATE nodes SET removed_at = NULL, confirmed_at = NULL WHERE id = ?`, own); err != nil {
		t.Fatal(err)
	}
	if got := e.owner.account(cliworker.Codex); got.NodeID != nil || got.NodeName != "" || got.NodeOnline {
		t.Fatalf("an unconfirmed computer was shown: %+v", got)
	}
	if _, err := e.db.Exec(`UPDATE nodes SET confirmed_at = 1, identity = 'someone-else' WHERE id = ?`, own); err != nil {
		t.Fatal(err)
	}
	if got := e.owner.account(cliworker.Codex); got.NodeID != nil || got.NodeName != "" || got.NodeOnline {
		t.Fatalf("a computer paired to another identity was shown: %+v", got)
	}
	if got := e.other.list().Accounts; len(got) > 0 {
		for _, a := range got {
			if a.NodeID != nil {
				t.Fatalf("another person's list shows a computer: %+v", a)
			}
		}
	}
}

func TestDisconnectingAnAccountOnAComputerNeedsNeitherWorker(t *testing.T) {
	e := newTurnEnv(t)
	acct := e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	node := e.addNode(e.owner.id, e.ws, "Laptop")
	conv := e.conversation(e.owner)
	expect(t, e.owner.patch("claude", map[string]any{"node_id": node}), http.StatusOK)
	placed := e.rowOf(e.owner.id, cliworker.Claude, 1)
	e.openNodeTurn(e.owner.id, e.ws, conv, node, placed, "t-gone")
	h := e.hooked()
	e.worker.Close()
	expect(t, e.owner.do(http.MethodDelete, base+"/claude", nil), http.StatusNoContent)
	if h.calls.Load() != 0 {
		t.Fatalf("the server's worker was asked %d times about an account on a computer", h.calls.Load())
	}
	if e.hasRow(e.owner.id, cliworker.Claude, 1) {
		t.Fatal("the account was not removed")
	}
	if k := e.endKind("t-gone"); k != "revoked" {
		t.Fatalf("the open turn of a removed account ended as %q", k)
	}
	_ = acct
}

func TestAStaleDisconnectDoesNotRemoveAnAccountThatMovedMeanwhile(t *testing.T) {
	e := newTurnEnv(t)
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	node := e.addNode(e.owner.id, e.ws, "Laptop")
	h := e.hooked()
	h.onLogout = func() {
		expect(t, e.owner.patch("claude", map[string]any{"node_id": node}), http.StatusOK)
	}
	expect(t, e.owner.do(http.MethodDelete, base+"/claude", nil), http.StatusNoContent)
	if now := e.rowOf(e.owner.id, cliworker.Claude, 1); now.node != node {
		t.Fatalf("a disconnect that began on the server removed the account that moved: %+v", now)
	}
}

func TestTheServersLoginDoesNotTouchAnAccountOnAComputer(t *testing.T) {
	e := newTurnEnv(t)
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	node := e.addNode(e.owner.id, e.ws, "Laptop")
	expect(t, e.owner.patch("claude", map[string]any{"node_id": node}), http.StatusOK)
	h := e.hooked()
	for name, call := range map[string]func() *httptest.ResponseRecorder{
		"start": func() *httptest.ResponseRecorder {
			return e.owner.do(http.MethodPost, base+"/claude/login", map[string]any{})
		},
		"poll": func() *httptest.ResponseRecorder { return e.owner.do(http.MethodGet, base+"/claude/login", nil) },
		"code": func() *httptest.ResponseRecorder {
			return e.owner.do(http.MethodPost, base+"/claude/login/code", map[string]string{"code": "x"})
		},
		"cancel": func() *httptest.ResponseRecorder { return e.owner.do(http.MethodDelete, base+"/claude/login", nil) },
		"check":  func() *httptest.ResponseRecorder { return e.owner.do(http.MethodPost, base+"/claude/check", nil) },
		"listed": func() *httptest.ResponseRecorder { return e.owner.do(http.MethodGet, base, nil) },
	} {
		rec := call()
		if name == "listed" {
			expect(t, rec, http.StatusOK)
			continue
		}
		expect(t, rec, http.StatusServiceUnavailable)
		if got := errorCode(t, rec); got != string(apierr.CodeCLINodeOffline) {
			t.Fatalf("%s: code = %s", name, got)
		}
	}
	if h.calls.Load() != 0 {
		t.Fatalf("the server's worker was asked %d times", h.calls.Load())
	}

	ctx := context.Background()
	user := e.owner.id
	a := ref{cli: cliworker.Claude}
	if _, err := e.db.Exec(`UPDATE cli_accounts SET state = 'connected', auth_method = 'chatgpt' WHERE user_id = ?`, user); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.setMethod(ctx, user, a, "claude.ai"); err != nil {
		t.Fatal(err)
	}
	if now := e.rowOf(user, cliworker.Claude, 1); now.authMethod != "chatgpt" {
		t.Fatalf("the server's login changed the method of an account on a computer: %q", now.authMethod)
	}
	if _, err := e.db.Exec(`UPDATE cli_accounts SET state = 'reconnect', auth_method = '' WHERE user_id = ?`, user); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.setConnected(ctx, user, a, "claude.ai"); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.setConnectedIfKnown(ctx, e.rowOf(user, cliworker.Claude, 1).pin(), 0, "claude.ai", nil); err != nil {
		t.Fatal(err)
	}
	if now := e.rowOf(user, cliworker.Claude, 1); now.state != Reconnect || now.authMethod != "" || now.node != node {
		t.Fatalf("the server's login reconnected an account on a computer: %+v", now)
	}
}

func TestNodeOfflineIs503(t *testing.T) {
	rec := httptest.NewRecorder()
	workerError(rec, httptest.NewRequest(http.MethodGet, "/", nil), ref{cli: cliworker.Claude}, fmt.Errorf("start: %w", ErrNodeOffline))
	expect(t, rec, http.StatusServiceUnavailable)
	if got := errorCode(t, rec); got != string(apierr.CodeCLINodeOffline) {
		t.Fatalf("code = %s", got)
	}
}

func TestASignInOnAPausedComputerSaysThatItIsPaused(t *testing.T) {
	for refusal, code := range map[error]apierr.Code{cliworker.ErrHeld: apierr.CodeNodePaused, cliworker.ErrUnsafeAccount: apierr.CodeNodeAccountUnsafe, cliworker.ErrAsksAlways: apierr.CodeNodeAsksAlways} {
		rec := httptest.NewRecorder()
		workerError(rec, httptest.NewRequest(http.MethodGet, "/", nil), ref{cli: cliworker.Claude}, fmt.Errorf("start: %w", refusal))
		expect(t, rec, http.StatusConflict)
		if got := errorCode(t, rec); got != string(code) {
			t.Fatalf("code = %s", got)
		}
	}
}

func TestAComputerThatKeepsAnotherPairingRefusesWithACodeAndTheServersWorkerDoesNot(t *testing.T) {
	for name, c := range map[string]struct {
		err    error
		status int
		code   apierr.Code
	}{
		"another account":    {offline(fmt.Errorf("start: %w", cliworker.ErrUnknownAccount)), http.StatusConflict, apierr.CodeNodeOtherAccount},
		"a damaged state":    {offline(fmt.Errorf("start: %w", cliworker.ErrNodeState)), http.StatusConflict, apierr.CodeNodeStateDamaged},
		"the server's own":   {fmt.Errorf("start: %w", cliworker.ErrUnknownAccount), http.StatusInternalServerError, apierr.CodeInternal},
		"an offline machine": {offline(cliworker.ErrUnreachable), http.StatusServiceUnavailable, apierr.CodeCLINodeOffline},
	} {
		rec := httptest.NewRecorder()
		workerError(rec, httptest.NewRequest(http.MethodGet, "/", nil), ref{cli: cliworker.Claude}, c.err)
		expect(t, rec, c.status)
		if got := errorCode(t, rec); got != string(c.code) {
			t.Fatalf("%s: code = %s", name, got)
		}
	}
	if err := offline(cliworker.ErrUnknownAccount); !errors.Is(err, cliworker.ErrUnknownAccount) {
		t.Fatalf("a poll can no longer tell that there is no sign-in: %v", err)
	}
}

func (e *env) principal(user, workspace, conversation int64) conversations.Principal {
	return conversations.Principal{User: user, Workspace: workspace, Conversation: conversation}
}

func TestAnAccountOnAComputerIsNeverPickedForTheServersWorker(t *testing.T) {
	e := newTurnEnv(t)
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	node := e.addNode(e.owner.id, e.ws, "Laptop")
	conv := e.conversation(e.owner)
	expect(t, e.owner.patch("claude", map[string]any{"node_id": node}), http.StatusOK)
	if _, err := e.db.Exec(`UPDATE cli_accounts SET state = 'connected' WHERE user_id = ?`, e.owner.id); err != nil {
		t.Fatal(err)
	}
	p := e.principal(e.owner.id, e.ws, conv)
	c, refusal, err := e.svc.pick(context.Background(), p, cliworker.Claude)
	if err != nil {
		t.Fatal(err)
	}
	if refusal == "" || c.row.id != 0 {
		t.Fatalf("pick chose %+v for an account on a computer", c)
	}

	server := e.addAccount(e.owner.id, cliworker.Claude, 2, "connected")
	if _, err := e.db.Exec(`INSERT INTO cli_switching (user_id, enabled) VALUES (?, 1)`, e.owner.id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`INSERT INTO cli_switch_queue (user_id, position, account_id) SELECT ?, id, id FROM cli_accounts WHERE user_id = ?`, e.owner.id, e.owner.id); err != nil {
		t.Fatal(err)
	}
	cands, err := e.svc.candidates(context.Background(), p)
	if err != nil {
		t.Fatal(err)
	}
	if len(cands) != 1 || cands[0].row.id != server.id {
		t.Fatalf("candidates = %+v", cands)
	}
}

func TestATurnIsNotStartedOnTheServerForAnAccountThatMovedAfterThePick(t *testing.T) {
	e := newTurnEnv(t)
	picked := e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	node := e.addNode(e.owner.id, e.ws, "Laptop")
	conv := e.conversation(e.owner)
	h := e.hooked()
	expect(t, e.owner.patch("claude", map[string]any{"node_id": node}), http.StatusOK)
	p := e.principal(e.owner.id, e.ws, conv)
	req := turnRequest{Turn: "t1", CLI: cliworker.Claude, Model: "default", Prompt: "hello"}
	if _, err := e.svc.start(context.Background(), p, req, fmt.Sprintf("c%d-t1", conv), choice{row: picked}, ""); err == nil {
		t.Fatal("a turn started on the server's worker for an account that had moved to a computer")
	}
	if h.turns.Load() != 0 {
		t.Fatal("the server's worker was asked to start the turn")
	}
	expect(t, e.owner.patch("claude", map[string]any{"node_id": nil}), http.StatusOK)
	if _, err := e.svc.start(context.Background(), p, req, fmt.Sprintf("c%d-t1", conv), choice{row: picked}, ""); err == nil {
		t.Fatal("a turn started for an account that moved to a computer and back since the pick")
	}
	if _, err := e.db.Exec(`DELETE FROM cli_accounts WHERE user_id = ?`, e.owner.id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.start(context.Background(), p, req, fmt.Sprintf("c%d-t1", conv), choice{row: picked}, ""); err == nil {
		t.Fatal("a turn started for an account that was removed")
	}
	if h.turns.Load() != 0 {
		t.Fatal("the server's worker was asked to start the turn of a removed account")
	}
}

func (e *env) conversationFor(user int64, workspace int64) int64 {
	e.t.Helper()
	agentIDs++
	var id int64
	if err := e.db.QueryRow(`INSERT INTO conversations (workspace_id, owner_id, agent_id) VALUES (?, ?, ?) RETURNING id`, workspace, user, agentIDs).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	return id
}

func (e *env) sessionRow(conversation int64, account int64) (string, int64, bool) {
	e.t.Helper()
	var id string
	var generation int64
	err := e.db.QueryRow(`SELECT session_id, generation FROM cli_sessions WHERE conversation_id = ? AND account_id = ?`, conversation, account).Scan(&id, &generation)
	if err == sql.ErrNoRows {
		return "", 0, false
	}
	if err != nil {
		e.t.Fatal(err)
	}
	return id, generation, true
}

func TestASessionBelongsToOnePlacementOfItsAccount(t *testing.T) {
	e := newTurnEnv(t)
	ctx := context.Background()
	first := e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	node := e.addNode(e.owner.id, e.ws, "Laptop")
	conv := e.conversation(e.owner)
	if err := e.svc.useSession(ctx, conv, first.pin(), "old-session"); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.recordSkills(ctx, conv, first.pin(), "old-session", "told"); err != nil {
		t.Fatal(err)
	}
	if id, ok, _ := e.svc.session(ctx, conv, first.pin()); !ok || id != "old-session" {
		t.Fatalf("session = %q, %v", id, ok)
	}

	expect(t, e.owner.patch("claude", map[string]any{"node_id": node}), http.StatusOK)
	moved := e.rowOf(e.owner.id, cliworker.Claude, 1)
	if _, ok, _ := e.svc.session(ctx, conv, moved.pin()); ok {
		t.Fatal("a session of the old placement is resumed on the new one")
	}

	if err := e.svc.useSession(ctx, conv, first.pin(), "late-session"); err != nil {
		t.Fatal(err)
	}
	if id, gen, _ := e.sessionRow(conv, first.id); id != "old-session" || gen != first.generation {
		t.Fatalf("a late event of the old placement wrote %q at %d", id, gen)
	}
	other := e.conversationFor(e.owner.id, e.ws)
	if err := e.svc.useSession(ctx, other, first.pin(), "late-new"); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := e.sessionRow(other, first.id); ok {
		t.Fatal("a late event of the old placement created a session")
	}
	if err := e.svc.recordSkills(ctx, conv, first.pin(), "old-session", "late-hash"); err != nil {
		t.Fatal(err)
	}
	var kept string
	if err := e.db.QueryRow(`SELECT skills_hash FROM cli_sessions WHERE conversation_id = ?`, conv).Scan(&kept); err != nil || kept != "told" {
		t.Fatalf("a late skills record of the old placement wrote %q (%v)", kept, err)
	}
	if err := e.svc.recordLimits(ctx, first.pin(), []cliworker.Limit{{Window: "late"}}); err != nil {
		t.Fatal(err)
	}
	if now := e.rowOf(e.owner.id, cliworker.Claude, 1); now.limits.Valid {
		t.Fatalf("a late usage event of the old placement recorded limits: %s", now.limits.String)
	}
	if _, err := e.db.Exec(`UPDATE cli_accounts SET state = 'connected' WHERE id = ?`, first.id); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.setReconnect(ctx, first.pin()); err != nil {
		t.Fatal(err)
	}
	if now := e.rowOf(e.owner.id, cliworker.Claude, 1); now.state != Connected {
		t.Fatal("a late login-required event of the old placement changed the new one")
	}

	if err := e.svc.useSession(ctx, conv, moved.pin(), "new-session"); err != nil {
		t.Fatal(err)
	}
	if id, gen, _ := e.sessionRow(conv, first.id); id != "new-session" || gen != moved.generation {
		t.Fatalf("the new placement's first session was not written: %q at %d", id, gen)
	}
	var hash string
	if err := e.db.QueryRow(`SELECT skills_hash FROM cli_sessions WHERE conversation_id = ?`, conv).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	if hash != "" {
		t.Fatalf("the new placement kept the old session's skills hash %q", hash)
	}
	if err := e.svc.recordSkills(ctx, conv, moved.pin(), "new-session", "told-now"); err != nil {
		t.Fatal(err)
	}
	if told, _ := e.svc.skillsTold(ctx, conv, moved.pin(), "new-session"); told != "told-now" {
		t.Fatalf("skills told = %q", told)
	}
	if told, _ := e.svc.skillsTold(ctx, conv, first.pin(), "old-session"); told != "" && told != sql.ErrNoRows.Error() {
		t.Fatalf("the old placement reads %q", told)
	}
}

func TestASlotRemovedAndMadeAgainDoesNotTakeTheOldSession(t *testing.T) {
	e := newTurnEnv(t)
	ctx := context.Background()
	first := e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	conv := e.conversation(e.owner)
	if _, err := e.db.Exec(`DELETE FROM cli_accounts WHERE id = ?`, first.id); err != nil {
		t.Fatal(err)
	}
	again := e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	if again.generation == first.generation {
		t.Fatal("a slot made again has the generation of the one removed")
	}
	if err := e.svc.useSession(ctx, conv, first.pin(), "late"); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := e.sessionRow(conv, again.id); ok {
		t.Fatal("a late event of a removed account wrote a session for the account made after it")
	}
	if err := e.svc.recordLimits(ctx, first.pin(), []cliworker.Limit{{Window: "late"}}); err != nil {
		t.Fatal(err)
	}
	if now := e.rowOf(e.owner.id, cliworker.Claude, 1); now.limits.String != `[{"window":"five_hour"}]` {
		t.Fatalf("limits = %q", now.limits.String)
	}
}

func TestAConversationResumesOnlyWhenItsLatestSessionIsThePinnedPlacement(t *testing.T) {
	e := newTurnEnv(t)
	ctx := context.Background()
	a := e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	b := e.addAccount(e.owner.id, cliworker.Claude, 2, "connected")
	node := e.addNode(e.owner.id, e.ws, "Laptop")
	conv := e.conversation(e.owner)
	if err := e.svc.useSession(ctx, conv, a.pin(), "on-a"); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.useSession(ctx, conv, b.pin(), "on-b"); err != nil {
		t.Fatal(err)
	}
	if last, _ := e.svc.lastSession(ctx, conv); last != b.pin() {
		t.Fatalf("last = %+v", last)
	}
	expect(t, e.owner.patch("claude-2", map[string]any{"node_id": node}), http.StatusOK)
	last, err := e.svc.lastSession(ctx, conv)
	if err != nil {
		t.Fatal(err)
	}
	if last == a.pin() || last.account != b.id || last.generation != b.generation {
		t.Fatalf("after the latest placement moved, the latest session is %+v: A would be resumed without what ran on B", last)
	}
	if _, ok, _ := e.svc.session(ctx, conv, a.pin()); !ok || last == a.pin() {
		t.Fatal("A's own session is still its own")
	}
}

func TestATurnOnTheServerPinsThePlacementItStartedOn(t *testing.T) {
	e := newTurnEnv(t)
	ctx := context.Background()
	first := e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	node := e.addNode(e.owner.id, e.ws, "Laptop")
	conv := e.conversation(e.owner)
	spec := cliworker.TurnSpec{ID: fmt.Sprintf("c%d-t9", conv), User: e.owner.id, CLI: cliworker.Claude, Slot: "", Conversation: conv}
	if got := e.svc.turnPin(ctx, e.owner.id, spec); got != first.pin() {
		t.Fatalf("pin with no record = %+v", got)
	}
	e.svc.mu.Lock()
	e.svc.pins[spec.ID] = first.pin()
	e.svc.mu.Unlock()
	expect(t, e.owner.patch("claude", map[string]any{"node_id": node}), http.StatusOK)
	expect(t, e.owner.patch("claude", map[string]any{"node_id": nil}), http.StatusOK)
	if got := e.svc.turnPin(ctx, e.owner.id, spec); got != first.pin() {
		t.Fatalf("a turn on the server re-attached after a move away and back took the placement %+v", got)
	}
	other := cliworker.TurnSpec{ID: fmt.Sprintf("c%d-t10", conv), User: e.owner.id, CLI: cliworker.Claude, Slot: "", Conversation: conv}
	expect(t, e.owner.patch("claude", map[string]any{"node_id": node}), http.StatusOK)
	if got := e.svc.turnPin(ctx, e.owner.id, other); got != (pin{}) {
		t.Fatalf("a turn with no recorded pin took the placement of an account on a computer: %+v", got)
	}
}

func TestACompletedServerTurnKeepsItsPinWhileTheWorkerRetainsIt(t *testing.T) {
	e := newTurnEnv(t)
	ctx := context.Background()
	first := e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	node := e.addNode(e.owner.id, e.ws, "Laptop")
	conv := e.conversation(e.owner)
	spec := cliworker.TurnSpec{ID: fmt.Sprintf("c%d-t9", conv), User: e.owner.id, CLI: cliworker.Claude, Slot: "", Conversation: conv}
	e.svc.mu.Lock()
	e.svc.pins[spec.ID] = first.pin()
	e.svc.mu.Unlock()
	e.svc.retirePin(spec.ID)
	expect(t, e.owner.patch("claude", map[string]any{"node_id": node}), http.StatusOK)
	expect(t, e.owner.patch("claude", map[string]any{"node_id": nil}), http.StatusOK)
	if got := e.svc.turnPin(ctx, e.owner.id, spec); got != first.pin() {
		t.Fatalf("a finished turn re-attached after a move away and back took the placement %+v", got)
	}
	e.svc.mu.Lock()
	e.svc.pinEnds[spec.ID] = time.Now().Add(-2 * pinRetention)
	e.svc.mu.Unlock()
	e.svc.retirePin("c0-other")
	e.svc.mu.Lock()
	_, kept := e.svc.pins[spec.ID]
	e.svc.mu.Unlock()
	if kept {
		t.Fatal("the pin of a turn the worker no longer retains was kept")
	}
}

func TestAStatusReplyOfAnEarlierPlacementDoesNotConnectTheCurrentOne(t *testing.T) {
	e := newTurnEnv(t)
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	node := e.addNode(e.owner.id, e.ws, "Laptop")
	h := e.hooked()
	h.status = &cliworker.AuthStatus{LoggedIn: true, Method: "old-status"}
	h.onStatus = func() {
		h.onStatus = nil
		expect(t, e.owner.patch("claude", map[string]any{"node_id": node}), http.StatusOK)
		expect(t, e.owner.patch("claude", map[string]any{"node_id": nil}), http.StatusOK)
	}
	expect(t, e.owner.do(http.MethodPost, base+"/claude/check", nil), http.StatusOK)
	if now := e.rowOf(e.owner.id, cliworker.Claude, 1); now.state != Reconnect || now.authMethod != "" {
		t.Fatalf("a status reply of the earlier placement connected the new one: %+v", now)
	}
}

func TestAMoveDoesNotLetALoginOfTheEarlierPlacementSettleLater(t *testing.T) {
	e := newTurnEnv(t)
	ctx := context.Background()
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	node := e.addNode(e.owner.id, e.ws, "Laptop")
	h := e.hooked()
	h.setInfo(&cliworker.LoginInfo{CLI: cliworker.Claude, State: cliworker.LoginConnected, StartedAt: time.Now()})
	expect(t, e.owner.patch("claude", map[string]any{"node_id": node}), http.StatusOK)
	rec := e.owner.patch("claude", map[string]any{"node_id": nil})
	expect(t, rec, http.StatusOK)
	if got := decode[Account](t, rec); got.State != Reconnect {
		t.Fatalf("the reply to a move back shows %q: the earlier login settled", got.State)
	}
	expect(t, e.owner.do(http.MethodGet, base, nil), http.StatusOK)
	if now := e.rowOf(e.owner.id, cliworker.Claude, 1); now.state != Reconnect {
		t.Fatalf("a move back left the account %q: the earlier login settled", now.state)
	}
	expect(t, e.owner.patch("claude", map[string]any{"node_id": node}), http.StatusOK)
	expect(t, e.owner.do(http.MethodDelete, base+"/claude", nil), http.StatusNoContent)
	if err := e.svc.settle(ctx, e.owner.id, cliworker.LoginInfo{CLI: cliworker.Claude, State: cliworker.LoginConnected, StartedAt: h.info.StartedAt}, false); err != nil {
		t.Fatal(err)
	}
	if e.hasRow(e.owner.id, cliworker.Claude, 1) {
		t.Fatal("a login of the earlier placement made the removed account again")
	}
}

func TestAMoveBackSucceedsWhenTheServersWorkerCannotBeAsked(t *testing.T) {
	e := newTurnEnv(t)
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	node := e.addNode(e.owner.id, e.ws, "Laptop")
	expect(t, e.owner.patch("claude", map[string]any{"node_id": node}), http.StatusOK)
	h := e.hooked()
	h.loginErr = errors.New("worker gone")
	expect(t, e.owner.patch("claude", map[string]any{"node_id": nil}), http.StatusOK)
	if now := e.rowOf(e.owner.id, cliworker.Claude, 1); now.node != 0 {
		t.Fatalf("the move back was not kept: %+v", now)
	}
}

func TestDeletingAnAccountOnAComputerNeedsNoServerCLI(t *testing.T) {
	e := newTurnEnv(t)
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	node := e.addNode(e.owner.id, e.ws, "Laptop")
	expect(t, e.owner.patch("claude", map[string]any{"node_id": node}), http.StatusOK)
	h := e.hooked()
	h.unavailable = true
	expect(t, e.owner.do(http.MethodDelete, base+"/claude", nil), http.StatusNoContent)
	if e.hasRow(e.owner.id, cliworker.Claude, 1) {
		t.Fatal("the account on a computer stayed because the server has no such CLI")
	}
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	rec := e.owner.do(http.MethodDelete, base+"/claude", nil)
	expect(t, rec, http.StatusServiceUnavailable)
	if !e.hasRow(e.owner.id, cliworker.Claude, 1) {
		t.Fatal("an account on the server was removed without its CLI")
	}
}

func TestAMoveWaitsForATurnBeingStartedOnTheServer(t *testing.T) {
	e := newTurnEnv(t)
	picked := e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	node := e.addNode(e.owner.id, e.ws, "Laptop")
	conv := e.conversation(e.owner)
	h := e.hooked()
	h.specs, h.hold, h.startErr = make(chan cliworker.TurnSpec, 1), make(chan struct{}), errors.New("stop here")
	p := e.principal(e.owner.id, e.ws, conv)
	started := make(chan struct{})
	go func() {
		defer close(started)
		_, _ = e.svc.start(context.Background(), p, turnRequest{Turn: "t1", CLI: cliworker.Claude, Model: "default", Prompt: "hello"}, fmt.Sprintf("c%d-t1", conv), choice{row: picked}, "")
	}()
	<-h.specs
	moved := make(chan *httptest.ResponseRecorder, 1)
	go func() { moved <- e.owner.patch("claude", map[string]any{"node_id": node}) }()
	select {
	case <-moved:
		t.Fatal("a move finished while the server's worker was starting a turn on the account")
	case <-time.After(150 * time.Millisecond):
	}
	close(h.hold)
	<-started
	expect(t, <-moved, http.StatusOK)
}

func TestAConversationDoesNotResumeAnOlderAccountAfterTheLatestOneMoved(t *testing.T) {
	e := newTurnEnv(t)
	ctx := context.Background()
	a := e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	b := e.addAccount(e.owner.id, cliworker.Claude, 2, "connected")
	node := e.addNode(e.owner.id, e.ws, "Laptop")
	conv := e.conversation(e.owner)
	h := e.hooked()
	h.specs, h.startErr = make(chan cliworker.TurnSpec, 4), errors.New("stop here")
	p := e.principal(e.owner.id, e.ws, conv)
	req := turnRequest{Turn: "t1", CLI: cliworker.Claude, Model: "default", Prompt: "hello", History: []historyEntry{{Role: "user", Text: "earlier"}}}
	run := func() cliworker.TurnSpec {
		t.Helper()
		_, _ = e.svc.start(ctx, p, req, fmt.Sprintf("c%d-t1", conv), choice{row: e.rowOf(e.owner.id, cliworker.Claude, 1)}, "")
		return <-h.specs
	}
	if err := e.svc.useSession(ctx, conv, a.pin(), "on-a"); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.recordSkills(ctx, conv, a.pin(), "on-a", ""); err != nil {
		t.Fatal(err)
	}
	if spec := run(); !spec.Resume || spec.Session != "on-a" {
		t.Fatalf("with only A's session the turn did not resume it: %+v", spec)
	}
	if err := e.svc.useSession(ctx, conv, b.pin(), "on-b"); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.recordSkills(ctx, conv, b.pin(), "on-b", ""); err != nil {
		t.Fatal(err)
	}
	expect(t, e.owner.patch("claude-2", map[string]any{"node_id": node}), http.StatusOK)
	spec := run()
	if spec.Resume || spec.Session == "on-a" || !strings.Contains(spec.Prompt, "earlier") {
		t.Fatalf("A was resumed without what ran on B: %+v", spec)
	}
}

func TestAMoveWaitsForALoginBeingStartedOnTheServer(t *testing.T) {
	e := newTurnEnv(t)
	e.addAccount(e.owner.id, cliworker.Claude, 1, "reconnect")
	node := e.addNode(e.owner.id, e.ws, "Laptop")
	h := e.hooked()
	login := cliworker.LoginInfo{CLI: cliworker.Claude, State: cliworker.LoginStarting, StartedAt: time.Now()}
	h.startHold, h.startEntered, h.afterStart = make(chan struct{}), make(chan struct{}), &login
	started := make(chan *httptest.ResponseRecorder, 1)
	go func() { started <- e.owner.do(http.MethodPost, base+"/claude/login", map[string]any{}) }()
	<-h.startEntered
	moved := make(chan *httptest.ResponseRecorder, 1)
	go func() { moved <- e.owner.patch("claude", map[string]any{"node_id": node}) }()
	select {
	case <-moved:
		t.Fatal("a move finished while the server's worker was starting a login on the account")
	case <-time.After(150 * time.Millisecond):
	}
	close(h.startHold)
	expect(t, <-started, http.StatusOK)
	expect(t, <-moved, http.StatusOK)
	expect(t, e.owner.patch("claude", map[string]any{"node_id": nil}), http.StatusOK)
	done := login
	done.State = cliworker.LoginConnected
	h.setInfo(&done)
	time.Sleep(300 * time.Millisecond)
	expect(t, e.owner.do(http.MethodGet, base, nil), http.StatusOK)
	if now := e.rowOf(e.owner.id, cliworker.Claude, 1); now.state != Reconnect || now.node != 0 {
		t.Fatalf("a login started before the account moved away and back connected the new placement: %+v", now)
	}
}

func TestADeleteThatFoundTheAccountOnAComputerDoesNotRemoveItOnTheServer(t *testing.T) {
	e := newTurnEnv(t)
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	node := e.addNode(e.owner.id, e.ws, "Laptop")
	expect(t, e.owner.patch("claude", map[string]any{"node_id": node}), http.StatusOK)
	h := e.hooked()
	h.unavailable = true
	unlock := e.svc.lockAccount(watchKey{e.owner.id, ref{cli: cliworker.Claude}})
	deleted := make(chan *httptest.ResponseRecorder, 1)
	go func() { deleted <- e.owner.do(http.MethodDelete, base+"/claude", nil) }()
	time.Sleep(200 * time.Millisecond)
	if _, err := e.db.Exec(`UPDATE cli_accounts SET node_id = NULL WHERE user_id = ?`, e.owner.id); err != nil {
		t.Fatal(err)
	}
	unlock()
	expect(t, <-deleted, http.StatusServiceUnavailable)
	if !e.hasRow(e.owner.id, cliworker.Claude, 1) {
		t.Fatal("a delete that found the account on a computer removed it after it moved to the server")
	}
}

func TestASecondStartOfARunningTurnDoesNotReplaceItsPin(t *testing.T) {
	e := newTurnEnv(t)
	ctx := context.Background()
	first := e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	node := e.addNode(e.owner.id, e.ws, "Laptop")
	conv := e.conversation(e.owner)
	id := fmt.Sprintf("c%d-t1", conv)
	e.svc.mu.Lock()
	e.svc.pins[id] = first.pin()
	e.svc.mu.Unlock()
	expect(t, e.owner.patch("claude", map[string]any{"node_id": node}), http.StatusOK)
	expect(t, e.owner.patch("claude", map[string]any{"node_id": nil}), http.StatusOK)
	h := e.hooked()
	p := e.principal(e.owner.id, e.ws, conv)
	req := turnRequest{Turn: "t1", CLI: cliworker.Claude, Model: "default", Prompt: "hello"}
	if _, err := e.svc.start(ctx, p, req, id, choice{row: e.rowOf(e.owner.id, cliworker.Claude, 1)}, ""); err == nil {
		t.Fatal("a second start of a running turn on another placement was allowed")
	}
	if h.turns.Load() != 0 {
		t.Fatal("the worker was asked to start a turn that is already running")
	}
	if got := e.svc.turnPin(ctx, e.owner.id, cliworker.TurnSpec{ID: id, User: e.owner.id, CLI: cliworker.Claude, Conversation: conv}); got != first.pin() {
		t.Fatalf("the running turn's pin became %+v", got)
	}
}

func TestAStartThatFailsKeepsThePinOfTheTurnAlreadyRunning(t *testing.T) {
	e := newTurnEnv(t)
	ctx := context.Background()
	first := e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	conv := e.conversation(e.owner)
	id := fmt.Sprintf("c%d-t1", conv)
	e.svc.mu.Lock()
	e.svc.pins[id] = first.pin()
	e.svc.mu.Unlock()
	h := e.hooked()
	h.startErr = errors.New("clash")
	p := e.principal(e.owner.id, e.ws, conv)
	req := turnRequest{Turn: "t1", CLI: cliworker.Claude, Model: "default", Prompt: "hello"}
	if _, err := e.svc.start(ctx, p, req, id, choice{row: first}, ""); err == nil {
		t.Fatal("the start did not fail")
	}
	e.svc.mu.Lock()
	got, ok := e.svc.pins[id]
	e.svc.mu.Unlock()
	if !ok || got != first.pin() {
		t.Fatalf("a failed second start removed or replaced the running turn's pin: %+v %v", got, ok)
	}
	h.startErr = errors.New("nothing running")
	other := fmt.Sprintf("c%d-t2", conv)
	if _, err := e.svc.start(ctx, p, req, other, choice{row: first}, ""); err == nil {
		t.Fatal("the start did not fail")
	}
	e.svc.mu.Lock()
	_, ok = e.svc.pins[other]
	e.svc.mu.Unlock()
	if !ok {
		t.Fatal("a start that failed on an unknown outcome dropped the pin of a turn the worker may have started")
	}
	h.startErr = fmt.Errorf("refused: %w", cliworker.ErrTurnClash)
	third := fmt.Sprintf("c%d-t3", conv)
	if _, err := e.svc.start(ctx, p, req, third, choice{row: first}, ""); err == nil {
		t.Fatal("the start did not fail")
	}
	e.svc.mu.Lock()
	_, ok = e.svc.pins[third]
	e.svc.mu.Unlock()
	if ok {
		t.Fatal("a start the worker refused as a clash left the pin it wrote")
	}
}

func TestALostStartReplyKeepsThePinOfTheTurnTheWorkerStarted(t *testing.T) {
	e := newTurnEnv(t)
	ctx := context.Background()
	first := e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	node := e.addNode(e.owner.id, e.ws, "Laptop")
	conv := e.conversation(e.owner)
	id := fmt.Sprintf("c%d-t1", conv)
	h := e.hooked()
	h.lostReply = true
	p := e.principal(e.owner.id, e.ws, conv)
	req := turnRequest{Turn: "t1", CLI: cliworker.Claude, Model: "default", Prompt: "hello"}
	if _, err := e.svc.start(ctx, p, req, id, choice{row: first}, ""); err == nil {
		t.Fatal("the lost reply was not an error")
	}
	expect(t, e.owner.patch("claude", map[string]any{"node_id": node}), http.StatusOK)
	expect(t, e.owner.patch("claude", map[string]any{"node_id": nil}), http.StatusOK)
	if got := e.svc.turnPin(ctx, e.owner.id, cliworker.TurnSpec{ID: id, User: e.owner.id, CLI: cliworker.Claude, Conversation: conv}); got != first.pin() {
		t.Fatalf("a turn the worker started whose start reply was lost took the placement %+v", got)
	}
}

func TestAReplacementStartInstallsItsPinBeforeTheWorkerCanPublishTheTurn(t *testing.T) {
	e := newTurnEnv(t)
	ctx := context.Background()
	a := e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	b := e.addAccount(e.owner.id, cliworker.Claude, 2, "connected")
	conv := e.conversation(e.owner)
	id := fmt.Sprintf("c%d-t1", conv)
	e.svc.mu.Lock()
	e.svc.pins[id] = a.pin()
	e.svc.mu.Unlock()
	e.svc.retirePin(id)
	h := e.hooked()
	seen := make(chan pin, 1)
	h.onStart = func() {
		seen <- e.svc.turnPin(ctx, e.owner.id, cliworker.TurnSpec{ID: id, User: e.owner.id, CLI: cliworker.Claude, Conversation: conv})
	}
	p := e.principal(e.owner.id, e.ws, conv)
	req := turnRequest{Turn: "t1", CLI: cliworker.Claude, Model: "default", Prompt: "hello"}
	if _, err := e.svc.start(ctx, p, req, id, choice{row: b}, ""); err != nil {
		t.Fatal(err)
	}
	if got := <-seen; got != b.pin() {
		t.Fatalf("while the worker started the replacement turn the pin was %+v, not the new placement's", got)
	}
}

func TestAStartThatAttachesToAFinishedTurnKeepsThePinItRanOn(t *testing.T) {
	e := newTurnEnv(t)
	ctx := context.Background()
	first := e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	node := e.addNode(e.owner.id, e.ws, "Laptop")
	conv := e.conversation(e.owner)
	id := fmt.Sprintf("c%d-t1", conv)
	e.svc.mu.Lock()
	e.svc.pins[id] = first.pin()
	e.svc.mu.Unlock()
	e.svc.retirePin(id)
	expect(t, e.owner.patch("claude", map[string]any{"node_id": node}), http.StatusOK)
	expect(t, e.owner.patch("claude", map[string]any{"node_id": nil}), http.StatusOK)
	h := e.hooked()
	h.attached = true
	p := e.principal(e.owner.id, e.ws, conv)
	req := turnRequest{Turn: "t1", CLI: cliworker.Claude, Model: "default", Prompt: "hello"}
	now := e.rowOf(e.owner.id, cliworker.Claude, 1)
	if _, err := e.svc.start(ctx, p, req, id, choice{row: now}, ""); err != nil {
		t.Fatal(err)
	}
	if got := e.svc.turnPin(ctx, e.owner.id, cliworker.TurnSpec{ID: id, User: e.owner.id, CLI: cliworker.Claude, Conversation: conv}); got != first.pin() {
		t.Fatalf("a start that attached to a turn that ran on %+v took the pin %+v", first.pin(), got)
	}
	h.attached = false
	other := fmt.Sprintf("c%d-t2", conv)
	e.svc.mu.Lock()
	e.svc.pins[other] = first.pin()
	e.svc.mu.Unlock()
	e.svc.retirePin(other)
	if _, err := e.svc.start(ctx, p, req, other, choice{row: now}, ""); err != nil {
		t.Fatal(err)
	}
	if got := e.svc.turnPin(ctx, e.owner.id, cliworker.TurnSpec{ID: other, User: e.owner.id, CLI: cliworker.Claude, Conversation: conv}); got != now.pin() {
		t.Fatalf("a new turn under an id whose old turn the worker forgot kept the old pin %+v", got)
	}
}
