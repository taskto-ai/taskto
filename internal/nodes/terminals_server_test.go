package nodes

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/net/websocket"

	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/deskterm"
)

type fakeRemoteShell struct {
	kind   string
	out    []byte
	seq    int64
	last   []byte
	taken  int
	typed  []byte
	sizes  []string
	reason string
	grown  chan struct{}
}

type fakeComputer struct {
	t        *testing.T
	identity string
	user     int64

	mu       sync.Mutex
	on       bool
	missing  bool
	next     int
	shells   map[string]*fakeRemoteShell
	requests []string
	opens    []string
	before   func(r *http.Request) (status int, body string)
	after    func(r *http.Request) bool
	place    string
	room     int
}

func newFakeComputer(t *testing.T, user int64, identity string) *fakeComputer {
	return &fakeComputer{t: t, identity: identity, user: user, on: true, shells: map[string]*fakeRemoteShell{}, room: deskterm.Chunk}
}

func (c *fakeComputer) set(change func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	change()
}

func (c *fakeComputer) asked(prefix string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, r := range c.requests {
		if strings.HasPrefix(r, prefix) {
			n++
		}
	}
	return n
}

func (c *fakeComputer) shell(id string) *fakeRemoteShell {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.shells[id]
}

func (c *fakeComputer) typed(id string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return string(c.shells[id].typed)
}

func (c *fakeComputer) ended(id string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.shells[id].reason
}

func (c *fakeComputer) show(id, text string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.shells[id]
	s.out = append(s.out, text...)
	close(s.grown)
	s.grown = make(chan struct{})
}

func (c *fakeComputer) end(id, reason string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := c.shells[id]
	if s.reason == "" {
		s.reason = reason
		close(s.grown)
		s.grown = make(chan struct{})
	}
}

func fakeRefusal(w http.ResponseWriter, status int, code, reason string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	out := map[string]any{"error": "no", "code": code}
	if reason != "" {
		out["reason"] = reason
	}
	_ = json.NewEncoder(w).Encode(out)
}

func fakeJSON(w http.ResponseWriter, v any) { _ = json.NewEncoder(w).Encode(v) }

func (c *fakeComputer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	c.mu.Lock()
	c.requests = append(c.requests, r.Method+" "+r.URL.Path)
	before, after, missing, place := c.before, c.after, c.missing, c.place
	c.mu.Unlock()
	if r.Header.Get(IdentityHeader) != c.identity {
		c.t.Errorf("%s %s came with another identity", r.Method, r.URL.Path)
	}
	if missing {
		http.NotFound(w, r)
		return
	}
	if before != nil {
		if status, reply := before(r); status != 0 {
			if place != "" {
				w.Header().Set(terminalStartHeader, place)
			}
			w.WriteHeader(status)
			_, _ = io.WriteString(w, reply)
			return
		}
	}
	rec := httptest.NewRecorder()
	c.answer(rec, r, body)
	if after != nil && !after(r) {
		panic(http.ErrAbortHandler)
	}
	for k, v := range rec.Header() {
		w.Header()[k] = v
	}
	w.WriteHeader(rec.Code)
	_, _ = w.Write(rec.Body.Bytes())
}

func (c *fakeComputer) answer(w http.ResponseWriter, r *http.Request, body []byte) {
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/terminals"), "/")
	if len(parts) == 1 {
		c.listOrOpen(w, r, body)
		return
	}
	id, step := parts[1], parts[2]
	c.mu.Lock()
	s, on := c.shells[id], c.on
	c.mu.Unlock()
	switch {
	case !on:
		c.end(id, "off")
		fakeRefusal(w, http.StatusForbidden, "terminals_off", "")
	case s == nil:
		fakeRefusal(w, http.StatusNotFound, "not_found", "")
	case step == "output":
		c.output(w, r, s)
	case step == "close":
		c.end(id, "closed")
		fakeJSON(w, map[string]string{"reason": c.ended(id)})
	case c.ended(id) != "":
		fakeRefusal(w, http.StatusGone, "ended", c.ended(id))
	case step == "input":
		c.input(w, r, s, body)
	case step == "resize":
		c.set(func() { s.sizes = append(s.sizes, string(body)) })
		w.WriteHeader(http.StatusNoContent)
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}

func (c *fakeComputer) listOrOpen(w http.ResponseWriter, r *http.Request, body []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if r.Method == http.MethodGet {
		list := []map[string]any{}
		for id, s := range c.shells {
			if s.reason == "" && c.on {
				list = append(list, map[string]any{"id": id, "kind": s.kind, "age_seconds": 3})
			}
		}
		fakeJSON(w, map[string]any{"on": c.on, "terminals": list})
		return
	}
	c.opens = append(c.opens, string(body))
	if !c.on {
		fakeRefusal(w, http.StatusForbidden, "terminals_off", "")
		return
	}
	c.next++
	id := fmt.Sprintf("%032x", c.next)
	var asked struct {
		Kind string `json:"kind"`
	}
	_ = json.Unmarshal(body, &asked)
	c.shells[id] = &fakeRemoteShell{kind: asked.Kind, out: []byte("$ "), grown: make(chan struct{})}
	fakeJSON(w, map[string]string{"id": id})
}

func (c *fakeComputer) output(w http.ResponseWriter, r *http.Request, s *fakeRemoteShell) {
	after, _ := strconv.Atoi(r.URL.Query().Get("after"))
	for {
		c.mu.Lock()
		out, reason, grown := s.out, s.reason, s.grown
		c.mu.Unlock()
		switch {
		case after > len(out):
			fakeRefusal(w, http.StatusConflict, "cursor", "")
			return
		case after < len(out) && (reason == "" || reason == "exited"):
			w.Header().Set(terminalStartHeader, strconv.Itoa(after))
			_, _ = w.Write(out[after:])
			return
		case reason != "":
			fakeRefusal(w, http.StatusGone, "ended", reason)
			return
		}
		select {
		case <-grown:
		case <-r.Context().Done():
			return
		}
	}
}

func (c *fakeComputer) input(w http.ResponseWriter, r *http.Request, s *fakeRemoteShell, body []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	seq, _ := strconv.ParseInt(r.URL.Query().Get("seq"), 10, 64)
	switch {
	case seq == s.seq && bytes.Equal(body, s.last):
	case seq == s.seq+1:
		s.seq, s.last, s.taken = seq, body, min(len(body), c.room)
		s.typed = append(s.typed, body[:s.taken]...)
	default:
		fakeRefusal(w, http.StatusConflict, "sequence", "")
		return
	}
	fakeJSON(w, map[string]any{"seq": s.seq, "taken": s.taken})
}

type terminalRig struct {
	*fixture
	node     int64
	computer *fakeComputer
	server   *httptest.Server
	tunnel   net.Conn
}

const (
	laptopLogin = 1
	strangers   = 2
	otherLogin  = 3
)

func newTerminalRig(t *testing.T) *terminalRig {
	t.Helper()
	f := newFixture(t)
	sum := sha256.Sum256([]byte("session3"))
	mustExec(t, f.raw, `INSERT INTO sessions(token_hash,user_id,expires_at,public_id) VALUES(?,1,'2099-01-01T00:00:00Z','id3')`, hex.EncodeToString(sum[:]))
	f.s.enableTerminals(true, terminalWaits{list: 2 * time.Second, call: 2 * time.Second, output: 4 * time.Second, renew: 20 * time.Millisecond, retry: 5 * time.Millisecond, lost: 300 * time.Millisecond},
		deskterm.Options{Every: 10 * time.Millisecond, CloseWait: time.Second})
	r := &terminalRig{fixture: f}
	r.node = r.confirmed()
	r.computer = newFakeComputer(t, 1, userIdentity(t, f.raw, 1))
	r.tunnel = r.join(r.node, r.computer)
	r.server = httptest.NewServer(f.h)
	t.Cleanup(func() {
		_ = f.s.Close()
		r.server.Close()
	})
	return r
}

func (r *terminalRig) confirmed() int64 {
	r.t.Helper()
	n := r.pair(1, "192.0.2.2:1")
	if w := r.request("POST", fmt.Sprintf("/api/me/nodes/%d/confirm", n.NodeID), `{"password":"`+testPassword+`","workspaces":[1]}`, 1, "192.0.2.1:1"); w.Code != 204 {
		r.t.Fatalf("confirm: %d", w.Code)
	}
	return n.NodeID
}

func (r *terminalRig) join(node int64, computer http.Handler) net.Conn {
	r.t.Helper()
	gate, nodeSide := tcpPair(r.t)
	go func() { _ = serveNodeLink(nodeSide, computer) }()
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	transport := &http.Transport{Protocols: protocols, DialContext: func(context.Context, string, string) (net.Conn, error) { return gate, nil }}
	ctx, cancel := context.WithTimeout(r.t.Context(), 5*time.Second)
	defer cancel()
	client, err := transport.NewClientConn(ctx, "http", "node:80")
	if err != nil {
		r.t.Fatal(err)
	}
	res, _, err := r.s.reg.ReserveFor(node, 1, userIdentity(r.t, r.raw, 1), r.s.reg.Current(node))
	if err != nil {
		r.t.Fatal(err)
	}
	if !res.Join(gate) || !res.SetClient(client) {
		r.t.Fatal("the reservation refused the tunnel")
	}
	return gate
}

func (r *terminalRig) path(suffix string) string {
	return fmt.Sprintf("/api/me/nodes/%d/terminals%s", r.node, suffix)
}

func (r *terminalRig) as(login int, method, path, body string, headers ...string) *httptest.ResponseRecorder {
	r.t.Helper()
	return r.request(method, path, body, login, "192.0.2.1:1", headers...)
}

func (r *terminalRig) turn(on bool) {
	r.t.Helper()
	body := `{"on":false}`
	if on {
		body = `{"on":true,"password":"` + testPassword + `"}`
	}
	if w := r.as(laptopLogin, "PUT", fmt.Sprintf("/api/me/nodes/%d/terminal", r.node), body); w.Code != 204 {
		r.t.Fatalf("turn %t: %d %s", on, w.Code, w.Body)
	}
}

func openTerminalBody(password string) string {
	return fmt.Sprintf(`{"kind":"shell","folder":"home","cols":80,"rows":24,"password":%q}`, password)
}

func (r *terminalRig) open(login int, password string) string {
	r.t.Helper()
	w := r.as(login, "POST", r.path(""), openTerminalBody(password))
	var out OpenedTerminal
	if w.Code != 201 || json.Unmarshal(w.Body.Bytes(), &out) != nil {
		r.t.Fatalf("open: %d %s", w.Code, w.Body)
	}
	return out.ID
}

func (r *terminalRig) refused(login int, password string, status int, code string) {
	r.t.Helper()
	w := r.as(login, "POST", r.path(""), openTerminalBody(password))
	if w.Code != status || !strings.Contains(w.Body.String(), `"`+code+`"`) {
		r.t.Fatalf("open: %d %s, want %d %s", w.Code, w.Body, status, code)
	}
}

func (r *terminalRig) listed(login int) ComputerTerminals {
	r.t.Helper()
	w := r.as(login, "GET", r.path(""), "")
	var out ComputerTerminals
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil {
		r.t.Fatalf("list: %d %s", w.Code, w.Body)
	}
	return out
}

func (r *terminalRig) dial(login int, id, origin string, headers ...string) (*websocket.Conn, error) {
	r.t.Helper()
	cfg, err := websocket.NewConfig("ws"+strings.TrimPrefix(r.server.URL, "http")+r.path("/"+id+"/live"), origin)
	if err != nil {
		r.t.Fatal(err)
	}
	cfg.Header.Set("Cookie", fmt.Sprintf("__Host-taskto_session=session%d", login))
	for i := 0; i+1 < len(headers); i += 2 {
		cfg.Header.Set(headers[i], headers[i+1])
	}
	return websocket.DialConfig(cfg)
}

func (r *terminalRig) attach(login int, id string, after int64) *websocket.Conn {
	r.t.Helper()
	ws, err := r.dial(login, id, r.server.URL)
	if err != nil {
		r.t.Fatal(err)
	}
	r.t.Cleanup(func() { _ = ws.Close() })
	if err := ws.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		r.t.Fatal(err)
	}
	r.say(ws, map[string]any{"op": "attach", "after": after, "cols": 80, "rows": 24})
	return ws
}

func (r *terminalRig) say(ws *websocket.Conn, v any) {
	r.t.Helper()
	if err := websocket.JSON.Send(ws, v); err != nil {
		r.t.Fatal(err)
	}
}

func (r *terminalRig) hear(ws *websocket.Conn, kinds ...string) deskterm.Event {
	r.t.Helper()
	var e deskterm.Event
	for _, kind := range kinds {
		e = deskterm.Event{}
		if err := websocket.JSON.Receive(ws, &e); err != nil || kind != "" && e.Type != kind {
			r.t.Fatalf("got %+v %v, want %s", e, err, kind)
		}
	}
	return e
}

func (r *terminalRig) events(action string) []string {
	r.t.Helper()
	rows, err := r.raw.Query(`SELECT details FROM audit_events WHERE action=? ORDER BY id`, action)
	if err != nil {
		r.t.Fatal(err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var details string
		if err := rows.Scan(&details); err != nil {
			r.t.Fatal(err)
		}
		out = append(out, details)
	}
	return out
}

func (r *terminalRig) endedAs(reason string) {
	r.t.Helper()
	soon(r.t, "the end is recorded as "+reason, func() bool {
		e := r.events("node_terminal_ended")
		return len(e) > 0 && strings.Contains(e[len(e)-1], `"reason":"`+reason+`"`)
	})
}

func soon(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(8 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("never: " + what)
}

func TestAnotherPersonReachesNoTerminalAndTheComputerHearsNothing(t *testing.T) {
	r := newTerminalRig(t)
	r.turn(true)
	id := r.open(laptopLogin, testPassword)
	besidesRenewals := func() int {
		return r.computer.asked("") - r.computer.asked("POST /terminals/"+id+"/renew")
	}
	before := besidesRenewals()
	for _, c := range [][3]string{
		{"GET", r.path(""), ""}, {"POST", r.path(""), openTerminalBody(testPassword)}, {"DELETE", r.path("/" + id), ""},
		{"GET", r.path("/" + id + "/live"), ""}, {"PUT", fmt.Sprintf("/api/me/nodes/%d/terminal", r.node), `{"on":true,"password":"` + testPassword + `"}`},
		{"PUT", fmt.Sprintf("/api/me/nodes/%d/terminal", r.node), `{"on":false}`},
	} {
		if w := r.as(strangers, c[0], c[1], c[2]); w.Code != 404 {
			t.Errorf("%s %s: %d %s", c[0], c[1], w.Code, w.Body)
		}
	}
	if ws, err := r.dial(strangers, id, r.server.URL); err == nil {
		_ = ws.Close()
		t.Error("a stranger's socket was accepted")
	}
	if got := besidesRenewals(); got != before {
		t.Errorf("the computer heard %d more requests", got-before)
	}
	if len(r.listed(laptopLogin).Terminals) != 1 || r.computer.ended(id) != "" {
		t.Error("a stranger ended the terminal")
	}
}

func TestAnotherLoginOfTheSamePersonSeesAndEndsButNeverAttaches(t *testing.T) {
	r := newTerminalRig(t)
	r.turn(true)
	id := r.open(laptopLogin, testPassword)
	r.hear(r.attach(otherLogin, id, 0), "gone")
	if r.computer.asked("GET /terminals/"+id) != 0 {
		t.Fatal("the other login read the output")
	}
	mine, theirs := r.listed(laptopLogin), r.listed(otherLogin)
	if len(mine.Terminals) != 1 || !mine.Terminals[0].Attachable || mine.Terminals[0].Folder != "home" || mine.Terminals[0].Kind != "shell" {
		t.Fatalf("mine %+v", mine)
	}
	if len(theirs.Terminals) != 1 || theirs.Terminals[0].Attachable {
		t.Fatalf("theirs %+v", theirs)
	}
	if w := r.as(otherLogin, "DELETE", r.path("/"+id), ""); w.Code != 204 || r.computer.ended(id) != "closed" {
		t.Fatalf("end: %d %q", w.Code, r.computer.ended(id))
	}
	if w := r.as(otherLogin, "DELETE", r.path("/"+id), ""); w.Code != 404 || !strings.Contains(w.Body.String(), "node_terminal_not_found") {
		t.Fatalf("end again: %d %s", w.Code, w.Body)
	}
}

func TestATokenOrAnotherOriginOpensNothing(t *testing.T) {
	r := newTerminalRig(t)
	r.turn(true)
	id := r.open(laptopLogin, testPassword)
	outputs := r.computer.asked("GET /terminals/" + id)
	for _, authorization := range []string{"Bearer tk_something", "Basic eDp5"} {
		for _, c := range [][3]string{{"GET", r.path(""), ""}, {"POST", r.path(""), openTerminalBody(testPassword)}, {"DELETE", r.path("/" + id), ""}, {"GET", r.path("/" + id + "/live"), ""}} {
			if w := r.as(laptopLogin, c[0], c[1], c[2], "Authorization", authorization); w.Code != 403 || !strings.Contains(w.Body.String(), "token_refused") {
				t.Errorf("%s %s with %s: %d", c[0], c[1], authorization, w.Code)
			}
		}
	}
	if w := r.as(laptopLogin, "POST", r.path(""), openTerminalBody(testPassword), "Origin", "https://other.example"); w.Code != 403 {
		t.Errorf("a foreign origin opened: %d", w.Code)
	}
	for _, origin := range []string{"https://other.example", "https" + strings.TrimPrefix(r.server.URL, "http")} {
		if ws, err := r.dial(laptopLogin, id, origin); err == nil {
			_ = ws.Close()
			t.Errorf("%s was accepted", origin)
		}
	}
	if len(r.computer.opens) != 1 || r.computer.asked("GET /terminals/"+id) != outputs {
		t.Error("the computer was asked")
	}
}

func TestEachSwitchCountsByItself(t *testing.T) {
	r := newTerminalRig(t)
	r.refused(laptopLogin, testPassword, 409, "node_terminal_off")
	if r.computer.asked("") != 0 {
		t.Fatal("the computer was asked while Settings has it off")
	}
	r.turn(true)
	desk := r.s.desk
	r.s.desk = nil
	r.refused(laptopLogin, testPassword, 403, "node_terminal_server_off")
	if w := r.as(laptopLogin, "PUT", fmt.Sprintf("/api/me/nodes/%d/terminal", r.node), `{"on":true,"password":"`+testPassword+`"}`); w.Code != 403 {
		t.Fatalf("turned on without the operator: %d", w.Code)
	}
	if got := r.listed(laptopLogin); got.Enabled || got.Computer != ComputerTerminalUnknown {
		t.Fatalf("%+v", got)
	}
	r.s.desk = desk
	if r.computer.asked("") != 0 {
		t.Fatal("the computer was asked while the operator has it off")
	}
	r.computer.set(func() { r.computer.on = false })
	r.refused(laptopLogin, testPassword, 409, "node_terminal_computer_off")
	if len(r.events("node_terminal_opened")) != 0 || len(r.computer.opens) != 0 {
		t.Fatal("an opening was tried while the computer said no")
	}
	r.computer.set(func() {
		r.computer.before = func(q *http.Request) (int, string) {
			if q.Method == "GET" {
				return 200, `{"on":true,"terminals":[]}`
			}
			return 0, ""
		}
	})
	r.refused(laptopLogin, testPassword, 409, "node_terminal_computer_off")
	r.endedAs("not_started")
	r.computer.set(func() { r.computer.on, r.computer.before = true, nil })
	r.open(laptopLogin, testPassword)
	mustExec(t, r.raw, `DELETE FROM node_workspaces WHERE node_id=?`, r.node)
	r.endedAs("access_lost")
	r.refused(laptopLogin, testPassword, 409, "node_terminal_off")
}

func TestTheSwitchNeedsThePasswordAndIsRecordedOnce(t *testing.T) {
	r := newTerminalRig(t)
	path := fmt.Sprintf("/api/me/nodes/%d/terminal", r.node)
	for _, body := range []string{`{"on":true}`, `{"on":true,"password":"wrong"}`, `{}`, `{"on":true,"password":"x","folder":"/"}`} {
		if w := r.as(laptopLogin, "PUT", path, body); w.Code != 400 && w.Code != 403 {
			t.Errorf("%s: %d", body, w.Code)
		}
	}
	if r.listed(laptopLogin).On || len(r.events("node_terminal_changed")) != 0 {
		t.Fatal("a refused change was made or recorded")
	}
	r.turn(false)
	r.turn(true)
	r.turn(true)
	r.turn(false)
	r.turn(false)
	if got := r.events("node_terminal_changed"); !slices.Equal(got, []string{`{"on":true}`, `{"on":false}`}) {
		t.Fatal(got)
	}
}

func TestThePasswordIsAskedAtTheFirstTerminalOfEachLoginAndComputer(t *testing.T) {
	r := newTerminalRig(t)
	r.turn(true)
	if !r.listed(laptopLogin).PasswordNeeded {
		t.Fatal("turning it on counted as the first terminal")
	}
	r.refused(laptopLogin, "", 400, "current_password_required")
	r.refused(laptopLogin, "wrong", 403, "wrong_password")
	if len(r.computer.opens) != 0 || len(r.events("node_terminal_opened")) != 0 {
		t.Fatal("a refused password opened something")
	}
	r.open(laptopLogin, testPassword)
	r.open(laptopLogin, "")
	if r.listed(laptopLogin).PasswordNeeded || !r.listed(otherLogin).PasswordNeeded {
		t.Fatal("the proof is not the login's own")
	}
	r.refused(otherLogin, "", 400, "current_password_required")
	first := r.node
	r.node = r.confirmed()
	r.join(r.node, newFakeComputer(t, 1, r.computer.identity))
	r.turn(true)
	r.refused(laptopLogin, "", 400, "current_password_required")
	r.node = first
	r.turn(false)
	r.turn(true)
	r.refused(laptopLogin, "", 400, "current_password_required")
}

func TestATerminalNeverMovesToAnotherComputer(t *testing.T) {
	r := newTerminalRig(t)
	r.turn(true)
	named := r.node
	r.node = r.confirmed()
	r.turn(true)
	other := r.computer
	r.refused(laptopLogin, testPassword, 409, "node_offline")
	if got := r.listed(laptopLogin).Computer; got != ComputerTerminalOffline {
		t.Fatal(got)
	}
	older := newFakeComputer(t, 1, r.computer.identity)
	older.missing = true
	r.join(r.node, older)
	r.refused(laptopLogin, testPassword, 409, "node_terminal_unsupported")
	if got := r.listed(laptopLogin).Computer; got != ComputerTerminalUnsupported {
		t.Fatal(got)
	}
	if err := r.s.Revoke(t.Context(), 1, r.node); err != nil {
		t.Fatal(err)
	}
	r.refused(laptopLogin, testPassword, 404, "not_found")
	if other.asked("") != 0 || len(r.events("node_terminal_opened")) != 0 || named == r.node {
		t.Fatal("another computer was asked, or an opening was recorded")
	}
}

func TestTheServerSendsASizeAndAFolderAndNothingElse(t *testing.T) {
	r := newTerminalRig(t)
	r.turn(true)
	for _, bad := range []string{
		`{"kind":"shell","folder":"/etc","cols":80,"rows":24}`, `{"kind":"shell","folder":"../x","cols":80,"rows":24}`, `{"kind":"shell","folder":"","cols":80,"rows":24}`,
		`{"kind":"sign_in","folder":"home","cols":80,"rows":24}`, `{"kind":"shell","folder":"home","cols":0,"rows":24}`, `{"kind":"shell","folder":"home","cols":80,"rows":1001}`,
		`{"kind":"shell","folder":"home","cols":80,"rows":24,"program":"/bin/sh"}`, `{"kind":"shell","folder":"home","cols":80,"rows":24,"env":{}}`,
	} {
		if w := r.as(laptopLogin, "POST", r.path(""), bad); w.Code != 400 {
			t.Errorf("%s: %d", bad, w.Code)
		}
	}
	if r.computer.asked("") != 0 {
		t.Fatal("a bad request reached the computer")
	}
	r.open(laptopLogin, testPassword)
	w := r.as(laptopLogin, "POST", r.path(""), `{"kind":"shell","folder":"00000000000000a1","cols":90,"rows":30}`)
	if w.Code != 201 {
		t.Fatalf("a listed folder: %d %s", w.Code, w.Body)
	}
	if want := []string{`{"cols":80,"folder":"home","kind":"shell","rows":24,"user":1}`, `{"cols":90,"folder":"00000000000000a1","kind":"shell","rows":30,"user":1}`}; !slices.Equal(r.computer.opens, want) {
		t.Fatal(r.computer.opens)
	}
}

func TestTheOpeningIsRecordedBeforeTheComputerIsAsked(t *testing.T) {
	r := newTerminalRig(t)
	r.turn(true)
	var recorded []string
	r.computer.set(func() {
		r.computer.before = func(q *http.Request) (int, string) {
			if q.Method == "POST" && q.URL.Path == "/terminals" {
				dbtest.Apart(func() { recorded = r.events("node_terminal_opened") })
			}
			return 0, ""
		}
	})
	r.open(laptopLogin, testPassword)
	if !slices.Equal(recorded, []string{`{"kind":"shell"}`}) {
		t.Fatalf("recorded when the request arrived: %v", recorded)
	}
	mustExec(t, r.raw, `CREATE TRIGGER no_audit BEFORE INSERT ON audit_events WHEN NEW.action='node_terminal_opened' BEGIN SELECT RAISE(ABORT,'no'); END`)
	if w := r.as(laptopLogin, "POST", r.path(""), openTerminalBody("")); w.Code != 500 || len(r.computer.opens) != 1 {
		t.Fatalf("a shell without its record: %d, %d opened", w.Code, len(r.computer.opens))
	}
}

func TestARefusedOrLostOpeningIsRecordedAsNotRunning(t *testing.T) {
	r := newTerminalRig(t)
	r.turn(true)
	r.open(laptopLogin, testPassword)
	for _, c := range []struct {
		status int
		body   string
		want   int
		code   string
		ended  string
	}{
		{404, `{"error":"x","code":"folder_gone"}`, 409, "node_terminal_folder_gone", "not_started"},
		{409, `{"error":"x","code":"limit"}`, 409, "node_terminal_limit", "not_started"},
		{409, `{"error":"x","code":"busy"}`, 409, "node_terminal_busy", "not_started"},
		{409, `{"error":"x","code":"paused"}`, 409, "node_paused", "not_started"},
		{409, `{"error":"x","code":"unsafe_account"}`, 409, "node_account_unsafe", "not_started"},
		{403, `{"error":"x","code":"root"}`, 502, "node_terminal_failed", "not_started"},
		{500, `{"error":"x","code":"not_started"}`, 502, "node_terminal_failed", "not_started"},
		{200, `{"id":"../../etc"}`, 502, "node_terminal_failed", "unconfirmed"},
		{200, `{"id":"` + strings.Repeat("a", 32) + `","more":1}`, 502, "node_terminal_failed", "unconfirmed"},
		{200, strings.Repeat("a", 5000), 502, "node_terminal_failed", "unconfirmed"},
		{302, ``, 502, "node_terminal_failed", "unconfirmed"},
		{200, `{"error":"x","code":"limit"}`, 502, "node_terminal_failed", "unconfirmed"},
	} {
		r.computer.set(func() {
			r.computer.before = func(q *http.Request) (int, string) {
				if q.Method == "POST" && q.URL.Path == "/terminals" {
					return c.status, c.body
				}
				return 0, ""
			}
		})
		r.refused(laptopLogin, "", c.want, c.code)
		r.endedAs(c.ended)
	}
	if len(r.events("node_terminal_opened")) != 13 || len(r.events("node_terminal_ended")) != 12 || len(r.listed(laptopLogin).Terminals) != 1 {
		t.Fatal("openings, endings and the list disagree")
	}
}

func TestAShellLeftByALostReplyIsClosedAtTheNextOpening(t *testing.T) {
	r := newTerminalRig(t)
	r.turn(true)
	mine := r.open(laptopLogin, testPassword)
	r.computer.set(func() {
		r.computer.after = func(q *http.Request) bool { return q.Method != "POST" || q.URL.Path != "/terminals" }
	})
	r.refused(laptopLogin, "", 409, "node_offline")
	r.endedAs("unconfirmed")
	r.computer.set(func() { r.computer.after = nil })
	left := fmt.Sprintf("%032x", 2)
	if r.computer.shell(left) == nil || r.computer.ended(left) != "" {
		t.Fatal("the fake lost nothing")
	}
	r.open(laptopLogin, "")
	if r.computer.ended(left) != "closed" || r.computer.ended(mine) != "" {
		t.Fatalf("left %q, mine %q", r.computer.ended(left), r.computer.ended(mine))
	}
}

func TestTheLimitOfOneComputer(t *testing.T) {
	r := newTerminalRig(t)
	r.turn(true)
	for range terminalsPerComputer {
		r.open(laptopLogin, testPassword)
	}
	r.refused(laptopLogin, "", 409, "node_terminal_limit")
	if len(r.computer.opens) != terminalsPerComputer {
		t.Fatal("the computer was asked for one more")
	}
}

func TestTypingShowingAndComingBack(t *testing.T) {
	r := newTerminalRig(t)
	r.turn(true)
	id := r.open(laptopLogin, testPassword)
	ws := r.attach(laptopLogin, id, 0)
	if e := r.hear(ws, "ready", "output"); string(e.Data) != "$ " {
		t.Fatal(e)
	}
	r.say(ws, map[string]any{"op": "input", "data": "ls\r"})
	r.say(ws, map[string]any{"op": "resize", "cols": 100, "rows": 40})
	soon(t, "the keys and the last size arrive", func() bool {
		r.computer.mu.Lock()
		defer r.computer.mu.Unlock()
		s := r.computer.shells[id]
		return string(s.typed) == "ls\r" && len(s.sizes) > 0 && s.sizes[len(s.sizes)-1] == `{"cols":100,"rows":40,"user":1}`
	})
	r.computer.show(id, "file\n")
	if e := r.hear(ws, "output"); e.Start != 2 || string(e.Data) != "file\n" {
		t.Fatal(e)
	}
	_ = ws.Close()
	r.computer.show(id, "more")
	renewed := r.computer.asked("POST /terminals/" + id + "/renew")
	soon(t, "the lease is renewed with no page", func() bool { return r.computer.asked("POST /terminals/"+id+"/renew") > renewed+2 })
	if e := r.hear(r.attach(laptopLogin, id, 7), "ready", "output"); e.Start != 7 || string(e.Data) != "more" {
		t.Fatal(e)
	}
}

func TestInputIsTypedOnceThroughLostRepliesAndAShellThatReadsSlowly(t *testing.T) {
	r := newTerminalRig(t)
	r.turn(true)
	id := r.open(laptopLogin, testPassword)
	lost := 0
	r.computer.set(func() {
		r.computer.room = 3
		r.computer.after = func(q *http.Request) bool {
			if strings.HasSuffix(q.URL.Path, "/input") && lost < 4 {
				lost++
				return lost%2 == 0
			}
			return true
		}
	})
	ws := r.attach(laptopLogin, id, 0)
	r.hear(ws, "ready", "output")
	r.say(ws, map[string]any{"op": "input", "data": "echo one two\r"})
	r.say(ws, map[string]any{"op": "input", "data": "three\r"})
	want := "echo one two\rthree\r"
	soon(t, "every key arrives", func() bool { return len(r.computer.typed(id)) >= len(want) })
	if got := r.computer.typed(id); got != want {
		t.Fatalf("typed %q", got)
	}
}

func TestATunnelThatComesBackKeepsTheTerminal(t *testing.T) {
	r := newTerminalRig(t)
	r.turn(true)
	r.s.desk.waits.lost = 5 * time.Second
	id := r.open(laptopLogin, testPassword)
	ws := r.attach(laptopLogin, id, 0)
	r.hear(ws, "ready", "output")
	if err := r.s.reg.Current(r.node).Release(); err != nil {
		t.Fatal(err)
	}
	r.say(ws, map[string]any{"op": "input", "data": "x"})
	time.Sleep(50 * time.Millisecond)
	r.join(r.node, r.computer)
	soon(t, "the key typed while it was away arrives", func() bool { return r.computer.typed(id) == "x" })
	r.computer.show(id, "back")
	if e := r.hear(ws, "output"); string(e.Data) != "back" {
		t.Fatal(e)
	}
}

func TestAComputerThatStaysAwayLosesTheTerminal(t *testing.T) {
	r := newTerminalRig(t)
	r.turn(true)
	id := r.open(laptopLogin, testPassword)
	ws := r.attach(laptopLogin, id, 0)
	r.hear(ws, "ready", "output")
	if err := r.s.reg.Current(r.node).Release(); err != nil {
		t.Fatal(err)
	}
	if e := r.hear(ws, "ended"); e.Reason != deskterm.Lost {
		t.Fatal(e)
	}
	r.endedAs("lost")
}

func TestEveryEndingClosesTheShellAndIsRecorded(t *testing.T) {
	for reason, end := range map[string]func(*terminalRig, string){
		"signed_out": func(r *terminalRig, _ string) {
			if w := r.as(laptopLogin, "POST", "/api/logout", `{}`); w.Code != 204 {
				r.t.Fatalf("logout: %d", w.Code)
			}
		},
		"turned_off":     func(r *terminalRig, _ string) { r.turn(false) },
		"server_stopped": func(r *terminalRig, _ string) { _ = r.s.Close() },
		"closed": func(r *terminalRig, id string) {
			if w := r.as(laptopLogin, "DELETE", r.path("/"+id), ""); w.Code != 204 {
				r.t.Fatalf("end: %d", w.Code)
			}
		},
		"off":      func(r *terminalRig, _ string) { r.computer.set(func() { r.computer.on = false }) },
		"exited":   func(r *terminalRig, id string) { r.computer.end(id, "exited") },
		"idle":     func(r *terminalRig, id string) { r.computer.end(id, "idle") },
		"no_grant": func(r *terminalRig, id string) { r.computer.end(id, "no_grant") },
		"lost":     func(r *terminalRig, id string) { r.computer.set(func() { delete(r.computer.shells, id) }) },
		"failed":   func(r *terminalRig, id string) { r.computer.end(id, "the secret words of the shell") },
	} {
		t.Run(reason, func(t *testing.T) {
			r := newTerminalRig(t)
			r.turn(true)
			id := r.open(laptopLogin, testPassword)
			shell := r.computer.shell(id)
			ws := r.attach(laptopLogin, id, 0)
			r.hear(ws, "ready", "output")
			end(r, id)
			if e := r.hear(ws, "ended"); string(e.Reason) != reason {
				t.Fatal(e)
			}
			r.endedAs(reason)
			r.computer.mu.Lock()
			alive := shell.reason == "" && r.computer.shells[id] != nil
			r.computer.mu.Unlock()
			if alive {
				t.Fatal("the shell still runs on the computer")
			}
			if n := len(r.events("node_terminal_ended")); n != 1 {
				t.Fatalf("%d endings recorded", n)
			}
		})
	}
}

func TestLosingTheComputerOrTheAccountEndsItsTerminals(t *testing.T) {
	for name, end := range map[string]func(*terminalRig){
		"removed": func(r *terminalRig) {
			if w := r.as(laptopLogin, "DELETE", fmt.Sprintf("/api/me/nodes/%d", r.node), ""); w.Code != 204 {
				r.t.Fatalf("remove: %d", w.Code)
			}
		},
		"no workspace left": func(r *terminalRig) {
			if w := r.as(laptopLogin, "PUT", fmt.Sprintf("/api/me/nodes/%d/workspaces", r.node), `{"workspaces":[]}`); w.Code != 204 {
				r.t.Fatalf("workspaces: %d", w.Code)
			}
		},
		"account disabled": func(r *terminalRig) {
			mustExec(r.t, r.raw, `UPDATE users SET disabled_at='2026-01-01T00:00:00.000Z' WHERE id=1`)
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newTerminalRig(t)
			r.turn(true)
			ws := r.attach(laptopLogin, r.open(laptopLogin, testPassword), 0)
			r.hear(ws, "ready", "output")
			end(r)
			r.hear(ws, "ended")
			soon(t, "the end is recorded", func() bool { return len(r.events("node_terminal_ended")) == 1 })
			if name != "account disabled" && r.count(`SELECT count(*) FROM node_terminals`) != 0 {
				t.Fatal("the switch outlived the computer's access")
			}
		})
	}
}

func TestTurningOffAnswersOnlyWhenTheShellsAreClosed(t *testing.T) {
	r := newTerminalRig(t)
	r.turn(true)
	id := r.open(laptopLogin, testPassword)
	r.turn(false)
	if r.computer.ended(id) != "closed" || len(r.events("node_terminal_ended")) != 1 {
		t.Fatalf("ended %q, %v", r.computer.ended(id), r.events("node_terminal_ended"))
	}
}

func TestARepliedLieEndsTheTerminalAndIsNeverShown(t *testing.T) {
	const secret = "words-of-the-computer"
	for name, reply := range map[string]struct {
		route  string
		status int
		body   string
		start  string
	}{
		"output with no place":      {"/output", 200, secret, ""},
		"output too large":          {"/output", 200, strings.Repeat("x", deskterm.Chunk+1), "64"},
		"output from before":        {"/output", 200, secret, "-1"},
		"a refusal of another kind": {"/output", 409, `{"error":"` + secret + `","code":"ended","reason":"idle"}`, ""},
		"an unknown code":           {"/output", 409, `{"error":"` + secret + `","code":"` + secret + `"}`, ""},
		"an unknown reason":         {"/output", 410, `{"error":"x","code":"ended","reason":"` + secret + `"}`, ""},
		"more keys taken":           {"/input", 200, `{"seq":1,"taken":9}`, ""},
		"another number":            {"/input", 200, `{"seq":2,"taken":1}`, ""},
		"fewer than none taken":     {"/input", 200, `{"seq":1,"taken":-1}`, ""},
		"a sequence refused":        {"/input", 409, `{"error":"x","code":"sequence","seq":7}`, ""},
	} {
		t.Run(name, func(t *testing.T) {
			var logs bytes.Buffer
			quiet := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
			defer slog.SetDefault(quiet)
			r := newTerminalRig(t)
			r.turn(true)
			id := r.open(laptopLogin, testPassword)
			ws := r.attach(laptopLogin, id, 0)
			r.hear(ws, "ready", "output")
			r.computer.set(func() {
				r.computer.place = reply.start
				r.computer.before = func(q *http.Request) (int, string) {
					if strings.HasSuffix(q.URL.Path, reply.route) {
						return reply.status, reply.body
					}
					return 0, ""
				}
			})
			if reply.route == "/input" {
				r.say(ws, map[string]any{"op": "input", "data": "x"})
			} else {
				r.computer.show(id, "!")
			}
			var e deskterm.Event
			for e.Type != "ended" {
				e = deskterm.Event{}
				if err := websocket.JSON.Receive(ws, &e); err != nil || strings.Contains(string(e.Data), secret) || len(e.Data) > 1 {
					t.Fatalf("%+v %v", e, err)
				}
			}
			if e.Reason != deskterm.Failed {
				t.Fatal(e)
			}
			r.endedAs("failed")
			if r.computer.ended(id) != "closed" {
				t.Fatal("the shell was left running")
			}
			if strings.Contains(logs.String(), secret) {
				t.Fatal("the computer's words are in the log")
			}
		})
	}
}

func databaseBytes(t *testing.T, d *sql.DB) string {
	t.Helper()
	var path string
	if err := d.QueryRow(`SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&path); err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	for _, name := range []string{path, path + "-wal"} {
		data, err := os.ReadFile(name)
		if err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		out.Write(data)
	}
	return out.String()
}

func TestNothingTypedOrShownIsKept(t *testing.T) {
	const typed, shown = "typed-marker-4711", "shown-marker-4712"
	var logs bytes.Buffer
	quiet := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	defer slog.SetDefault(quiet)
	r := newTerminalRig(t)
	r.turn(true)
	id := r.open(laptopLogin, testPassword)
	ws := r.attach(laptopLogin, id, 0)
	r.hear(ws, "ready", "output")
	r.say(ws, map[string]any{"op": "input", "data": typed})
	soon(t, "the marker is typed", func() bool { return r.computer.typed(id) == typed })
	r.computer.show(id, shown)
	if e := r.hear(ws, "output"); string(e.Data) != shown {
		t.Fatal(e)
	}
	r.computer.set(func() {
		r.computer.before = func(*http.Request) (int, string) { return 500, shown + typed }
	})
	r.hear(ws, "ended")
	r.endedAs("failed")
	kept := databaseBytes(t, r.raw)
	if !strings.Contains(kept, `{"kind":"shell"}`) {
		t.Fatal("the files don't show the audit log")
	}
	for _, marker := range []string{typed, shown} {
		if strings.Contains(kept, marker) || strings.Contains(logs.String(), marker) {
			t.Errorf("%s was kept", marker)
		}
	}
}

func TestNoToolOpensReadsOrTypesIntoATerminal(t *testing.T) {
	raw, err := os.ReadFile("../agenttools/tools.json")
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) < 1000 || strings.Contains(strings.ToLower(string(raw)), "terminal") {
		t.Fatal("a tool names a terminal")
	}
	r := newTerminalRig(t)
	r.turn(true)
	mux := http.NewServeMux()
	r.s.toolsRoute(mux)
	r.s.tunnelRoutes(mux)
	for _, path := range []string{r.path(""), r.path("/x/live"), "/terminals"} {
		for _, method := range []string{"GET", "POST"} {
			if _, pattern := mux.Handler(httptest.NewRequest(method, path, nil)); pattern != "" {
				t.Errorf("%s %s is served to a computer or its tools by %s", method, path, pattern)
			}
		}
	}
}

func (r *terminalRig) switchAgain() {
	mustExec(r.t, r.raw, `DELETE FROM node_terminals WHERE node_id=?`, r.node)
	mustExec(r.t, r.raw, `INSERT INTO node_terminals(node_id,user_id,turned_on_at) VALUES(?,1,1)`, r.node)
}

func TestASwitchTurnedOffAndOnAgainIsAnotherSwitch(t *testing.T) {
	r := newTerminalRig(t)
	r.turn(true)
	ws := r.attach(laptopLogin, r.open(laptopLogin, testPassword), 0)
	r.hear(ws, "ready", "output")
	r.switchAgain()
	if e := r.hear(ws, "ended"); e.Reason != deskterm.AccessLost {
		t.Fatal(e)
	}
	r.endedAs("access_lost")

	var once sync.Once
	r.computer.set(func() {
		r.computer.before = func(q *http.Request) (int, string) {
			if q.Method == "GET" && q.URL.Path == "/terminals" {
				once.Do(r.switchAgain)
			}
			return 0, ""
		}
	})
	r.refused(laptopLogin, testPassword, 409, "node_terminal_off")
	if len(r.events("node_terminal_opened")) != 1 || len(r.computer.opens) != 1 {
		t.Fatal("it opened under a switch it had not seen")
	}
}

func TestTheEndIsRecordedOnceTheDatabaseTakesItAgain(t *testing.T) {
	r := newTerminalRig(t)
	r.turn(true)
	id := r.open(laptopLogin, testPassword)
	mustExec(t, r.raw, `CREATE TRIGGER refuse_ends BEFORE INSERT ON audit_events WHEN NEW.action='node_terminal_ended' BEGIN SELECT RAISE(ABORT, 'not now'); END`)
	r.computer.end(id, "exited")
	soon(t, "the terminal is no longer listed", func() bool { return len(r.listed(laptopLogin).Terminals) == 0 })
	time.Sleep(50 * time.Millisecond)
	if len(r.events("node_terminal_ended")) != 0 {
		t.Fatal("the trigger refused nothing")
	}
	mustExec(t, r.raw, `DROP TRIGGER refuse_ends`)
	r.endedAs("exited")
	if n := len(r.events("node_terminal_ended")); n != 1 {
		t.Fatalf("%d endings recorded", n)
	}
}

func TestALoginThatStillHoldsIsNotToldToSignInAgain(t *testing.T) {
	r := newTerminalRig(t)
	owner := deskterm.Owner{User: 1, Login: "id1", Target: r.node}
	req := httptest.NewRequest("POST", r.path(""), nil)
	if err := lostLogin(r.accounts, req, owner); !errors.Is(err, deskterm.ErrLogin) {
		t.Fatalf("no login: %v", err)
	}
	req.Header.Set("Cookie", "__Host-taskto_session=session1")
	if err := lostLogin(r.accounts, req, owner); !errors.Is(err, deskterm.ErrStop) {
		t.Fatalf("the login holds: %v", err)
	}
	req = req.WithContext(func() context.Context { c, stop := context.WithCancel(t.Context()); stop(); return c }())
	if err := lostLogin(r.accounts, req, owner); err == nil || errors.Is(err, deskterm.ErrLogin) {
		t.Fatalf("the login could not be read: %v", err)
	}
}

func TestAnOpeningCutShortSaysWhetherTheLoginStillHolds(t *testing.T) {
	r := newTerminalRig(t)
	r.turn(true)
	restore := false
	expire := func(at string) {
		dbtest.Apart(func() { mustExec(t, r.raw, `UPDATE sessions SET expires_at=? WHERE public_id='id1'`, at) })
	}
	r.computer.set(func() {
		r.computer.before = func(q *http.Request) (int, string) {
			if q.Method == "POST" && q.URL.Path == "/terminals" {
				expire("2000-01-01T00:00:00Z")
				time.Sleep(500 * time.Millisecond)
				if restore {
					expire("2099-01-01T00:00:00Z")
				}
			}
			return 0, ""
		}
	})
	r.refused(laptopLogin, testPassword, 401, "not_logged_in")
	expire("2099-01-01T00:00:00Z")
	restore = true
	r.refused(laptopLogin, testPassword, 409, "node_terminal_busy")
}
