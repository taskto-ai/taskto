//go:build unix

package cliworker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker/opencodeacp"
)

func TestOpenCodeWorkerApprovalAndCleanup(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "opencode")
	if err := os.WriteFile(bin, []byte(openCodeFixture), 0o700); err != nil {
		t.Fatal(err)
	}
	w, err := New(Config{
		Layout: Layout{Root: t.TempDir()}, UnsafePrivileged: os.Geteuid() == 0,
		TurnTimeout: 5 * time.Second, StopGrace: time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	w.cfg.Bins = map[CLI]string{openCode: bin}
	a := AccountForTest(1)
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	if err := w.Reconcile(ctx, Census{Boot: a.Boot, Installation: a.Installation, Before: time.Now(), Owners: map[int64]string{a.User: a.Identity}}); err != nil {
		t.Fatal(err)
	}
	spec := TurnSpec{ID: "first", User: a.User, Identity: a.Identity, Boot: a.Boot, Installation: a.Installation, CLI: openCode, Conversation: 7, Prompt: "first"}
	if !w.Available(openCode) {
		t.Fatal("OpenCode is not available with its binary configured")
	}
	spec.Permissions = Ask
	first, _, err := w.Start(spec)
	if err != nil {
		t.Fatal(err)
	}
	ask := waitOpenCodeEvent(t, ctx, first, EventPermission)
	if ask.Permission == nil || ask.Permission.Tool != "execute" || ask.Permission.Input != "pwd" {
		t.Fatalf("permission = %+v", ask)
	}
	spec.ID, spec.Prompt, spec.Resume, spec.Session = "second", "second", true, "ses_fixture"
	second, _, err := w.start(spec)
	if err != nil {
		t.Fatal(err)
	}
	waitOpenCodeEvent(t, ctx, second, EventNotice)
	if pending := w.Permissions(a, 7); len(pending) != 1 || pending[0].Turn != "first" || pending[0].Kind != ActionCommand || pending[0].Tool != "execute" || pending[0].Input != "pwd" {
		t.Fatalf("concurrent permissions: %+v", pending)
	}
	if err := w.Answer(a, 7, ask.Permission.ID, true); err != nil {
		t.Fatal(err)
	}
	if done := waitOpenCodeEvent(t, ctx, first, EventDone); done.Status != StatusOK || done.Text != "hello" {
		t.Fatalf("first turn: %+v", done)
	}
	events, _, _ := first.Events(0)
	if !slices.ContainsFunc(events, func(e Event) bool { return e.Type == EventSession && e.Session == "ses_fixture" }) ||
		!slices.ContainsFunc(events, func(e Event) bool {
			return e.Type == EventUsage && e.Tokens != nil && reflect.DeepEqual(*e.Tokens, Tokens{Input: 12, Output: 3, CacheRead: Count(7), CacheWrite: Count(4)})
		}) {
		t.Fatalf("first turn events: %+v", events)
	}
	waitOpenCodeEvent(t, ctx, second, EventPermission)
	w.StopTurnOf(a, second.spec.ID)
	if done := waitOpenCodeEvent(t, ctx, second, EventDone); done.Status != StatusStopped {
		t.Fatalf("second turn: %+v", done)
	}
	if pending := w.Permissions(a, 7); len(pending) != 0 {
		t.Fatalf("cancel left approvals: %+v", pending)
	}
	dir := w.cfg.Layout.Home(first.acct.home).Conversation(7)
	if b, err := os.ReadFile(filepath.Join(dir, "fixture.log")); err != nil || string(b) != "first\nclosed\nsecond\n" {
		t.Fatalf("process lifecycle: %q, %v", b, err)
	}

	spec.ID, spec.Prompt = "third", "third"
	third, _, err := w.start(spec)
	if err != nil {
		t.Fatal(err)
	}
	if done := waitOpenCodeEvent(t, ctx, third, EventDone); done.Status != StatusFailed || !strings.Contains(done.Text, "invalid OpenCode ACP message") {
		t.Fatalf("unacknowledged prompt: %+v", done)
	}
	if b, err := os.ReadFile(filepath.Join(dir, "fixture.log")); err != nil || strings.Count(string(b), "third\n") != 1 {
		t.Fatalf("unacknowledged prompt was replayed: %q, %v", b, err)
	}
}

func TestOpenCodeStatusSlots(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "opencode")
	fixture := `#!/bin/sh
if [ "$*" != "auth list --standalone --format json" ]; then exit 1; fi
case "$XDG_DATA_HOME" in
  */opencode-2/data) printf '%s' '[{"id":"openai","name":"OpenAI","connections":[{"type":"credential","id":"synthetic","label":"Synthetic","method":"key"}]}]' ;;
  */opencode-3/data) printf '%s' 'synthetic-secret invalid output' ;;
  */opencode/data) printf '%s' '[]' ;;
  *) exit 1 ;;
esac
`
	if err := os.WriteFile(bin, []byte(fixture), 0o700); err != nil {
		t.Fatal(err)
	}
	w, err := New(Config{Layout: Layout{Root: t.TempDir()}, UnsafePrivileged: os.Geteuid() == 0})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	w.cfg.Bins = map[CLI]string{openCode: bin}
	a := AccountForTest(1)
	if err := w.Reconcile(t.Context(), Census{Boot: a.Boot, Installation: a.Installation, Before: time.Now(), Owners: map[int64]string{a.User: a.Identity}}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.resolve(a, true); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		slot               Slot
		connected, invalid bool
	}{{"", false, false}, {"2", true, false}, {"3", false, true}} {
		st, err := w.OpenCodeStatus(t.Context(), a, tc.slot)
		if (err != nil) != tc.invalid || st.LoggedIn != tc.connected || st.Method != "" || (err != nil && strings.Contains(err.Error(), "synthetic-secret")) {
			t.Errorf("slot %q: status %+v, error %v", tc.slot, st, err)
		}
	}
}

func TestOpenCodeImportKey(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "opencode")
	fixture := `#!/bin/sh
[ "$*" = "auth import --standalone" ] || exit 1
case "$XDG_DATA_HOME" in */opencode-2/data) ;; *) exit 2 ;; esac
input=$(cat)
printf '%s' "$input" >&2
[ "$input" = '[{"active":true,"id":"taskto-openai","integrationID":"openai","label":"TaskTo","value":{"key":"synthetic-key","type":"key"}}]' ] || exit 3
`
	if err := os.WriteFile(bin, []byte(fixture), 0o700); err != nil {
		t.Fatal(err)
	}
	w, err := New(Config{Layout: Layout{Root: t.TempDir()}, UnsafePrivileged: os.Geteuid() == 0})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	w.cfg.Bins = map[CLI]string{openCode: bin}
	a := AccountForTest(1)
	if err := w.Reconcile(t.Context(), Census{Boot: a.Boot, Installation: a.Installation, Before: time.Now(), Owners: map[int64]string{a.User: a.Identity}}); err != nil {
		t.Fatal(err)
	}
	if err := w.ImportOpenCodeKey(t.Context(), a, "2", "synthetic-key"); err != nil {
		t.Fatal(err)
	}
	if err := w.ImportOpenCodeKey(t.Context(), a, "2", "rejected-synthetic-key"); !errors.Is(err, ErrOpenCodeImportUnconfirmed) || strings.Contains(err.Error(), "rejected-synthetic-key") {
		t.Fatalf("unexpected error: %v", err)
	}
	if err := w.ImportOpenCodeKey(t.Context(), a, "2", ""); err == nil {
		t.Fatal("empty key accepted")
	}
}

func waitOpenCodeEvent(t *testing.T, ctx context.Context, turn *Turn, typ EventType) Event {
	t.Helper()
	after := 0
	for {
		events, done, err := turn.Wait(ctx, after)
		if err != nil {
			t.Fatalf("waiting for %s: %v", typ, err)
		}
		for _, e := range events {
			if e.Type == typ {
				return e
			}
			if e.Type == EventDone {
				t.Fatalf("turn ended before %s: %+v", typ, e)
			}
		}
		if done {
			t.Fatalf("turn ended before %s", typ)
		}
		after += len(events)
	}
}

const openCodeFixture = `#!/bin/sh
set -eu
[ "$1" = acp ]
case "$XDG_DATA_HOME" in */config/opencode/data) ;; *) exit 7 ;; esac
IFS= read -r req
case "$req" in *'"method":"initialize"'*) ;; *) exit 2 ;; esac
printf '%s\n' '{"jsonrpc":"2.0","id":1,"result":{"protocolVersion":1}}'
IFS= read -r req
case "$req" in
  *'"method":"session/new"'*) mode=new ;;
  *'"method":"session/resume"'*) mode=resume; grep -qx closed fixture.log ;;
  *) exit 3 ;;
esac
printf '%s\n' '{"jsonrpc":"2.0","id":2,"result":{"sessionId":"ses_fixture"}}'
IFS= read -r req
case "$req" in
  *'"text":"first"'*) [ "$mode" = new ]; printf '%s\n' first >> fixture.log ;;
  *'"text":"second"'*) [ "$mode" = resume ]; printf '%s\n' second >> fixture.log ;;
  *'"text":"third"'*) printf '%s\n' third >> fixture.log; printf '%s\n' invalid; exec sleep 30 ;;
  *) exit 4 ;;
esac
printf '%s\n' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_fixture","update":{"sessionUpdate":"tool_call","toolCallId":"tool1","title":"Run a tool","kind":"execute","rawInput":{"command":"pwd"}}}}'
printf '%s\n' '{"jsonrpc":"2.0","id":"permission","method":"session/request_permission","params":{"sessionId":"ses_fixture","toolCall":{"toolCallId":"tool1","kind":"execute"},"options":[{"optionId":"once","kind":"allow_once"},{"optionId":"deny","kind":"reject_once"}]}}'
IFS= read -r decision
case "$decision" in *'"optionId":"once"'*) ;; *) exit 5 ;; esac
printf '%s\n' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_fixture","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"hello"}}}}'
printf '%s\n' '{"jsonrpc":"2.0","id":3,"result":{"stopReason":"end_turn","usage":{"inputTokens":12,"outputTokens":3,"cachedReadTokens":7,"cachedWriteTokens":4}}}'
if IFS= read -r req; then exit 6; fi
printf '%s\n' closed >> fixture.log
`

func TestOpenCodePartialToolUpdates(t *testing.T) {
	var event Event
	update := openCodeUpdates{emit: func(e Event) { event = e }, calls: make(map[string]openCodeCall)}
	update.tool(opencodeacp.ToolCall{ID: "call", ToolKind: "read", Title: "Read a file", Status: "completed", RawInput: json.RawMessage(`{"path":"sample"}`)}, nil)
	update.tool(opencodeacp.ToolCall{ID: "call", RawOutput: json.RawMessage(`"done"`)}, nil)
	if event.Tool == nil || event.Tool.Status != "completed" || event.Tool.Output != "done" || event.Tool.Name != "read" {
		t.Fatalf("output-only update = %+v", event.Tool)
	}
	name, input := update.permissionDetails(opencodeacp.ToolCall{ID: "call", ToolKind: "edit", Title: "Edit a file", RawInput: json.RawMessage(`{"path":"other"}`)})
	if name != "edit" || input != `{"path":"other"}` {
		t.Fatalf("explicit permission details = %q, %q", name, input)
	}
}

func openCodeEvents(t *testing.T, lines ...string) (events []Event, answer string) {
	t.Helper()
	update := openCodeUpdates{emit: func(e Event) { events = append(events, e) }, calls: make(map[string]openCodeCall)}
	for _, line := range lines {
		var up opencodeacp.Update
		if err := json.Unmarshal([]byte(line), &up); err != nil {
			t.Fatal(err)
		}
		update.handle(up)
	}
	return events, update.answer
}

func TestOpenCodesTasktoToolsHaveTheNameTheOtherPartsKnow(t *testing.T) {
	events, _ := openCodeEvents(t,
		`{"sessionUpdate":"tool_call","toolCallId":"a","name":"taskto_browser_help","title":"taskto_browser_help","kind":"other","status":"pending","rawInput":{}}`,
		`{"sessionUpdate":"tool_call_update","toolCallId":"a","status":"in_progress","kind":"other","title":"taskto_browser_help","rawInput":{"reason":"login","message":"Sign in please"}}`,
		`{"sessionUpdate":"tool_call_update","toolCallId":"a","status":"completed","content":[{"type":"content","content":{"type":"text","text":"{\"note\":\"asked\"}"}}],"rawOutput":{"metadata":{"truncated":false}}}`,
	)
	if len(events) != 3 {
		t.Fatalf("events = %+v", events)
	}
	for _, e := range events {
		if e.Tool.Name != "taskto__browser_help" {
			t.Errorf("name = %q", e.Tool.Name)
		}
	}
	if asked := events[1].Tool; asked.Status != "in_progress" || asked.Input != `{"reason":"login","message":"Sign in please"}` {
		t.Errorf("asked = %+v", asked)
	}
	if done := events[2].Tool; done.Status != "completed" || done.Output != `{"note":"asked"}` {
		t.Errorf("done = %+v", done)
	}
}

func TestAnAppOpenCodeSavesIsNamedInItsEvent(t *testing.T) {
	save := func(status string) *Tool {
		events, _ := openCodeEvents(t,
			`{"sessionUpdate":"tool_call","toolCallId":"a","name":"taskto_create_app","title":"taskto_create_app","kind":"other","status":"pending","rawInput":{"space_id":3,"name":"Trips"}}`,
			`{"sessionUpdate":"tool_call_update","toolCallId":"a","status":"`+status+`","content":[{"type":"content","content":{"type":"text","text":"{\"id\":7,\"space_id\":3,\"name\":\"Trips\"}"}}]}`,
		)
		return events[len(events)-1].Tool
	}
	done := save("completed")
	if done.Saved == nil || done.Saved.App != 7 || done.Saved.Space != 3 {
		t.Errorf("saved = %+v", done.Saved)
	}
	if done.Changed == nil || done.Changed.Kind != "app" || done.Changed.App != 7 {
		t.Errorf("changed = %+v", done.Changed)
	}
	if failed := save("failed"); failed.Saved != nil || failed.Changed != nil {
		t.Errorf("a failed call = %+v", failed)
	}
}

func TestACommandCantPassForATasktoToolInOpenCode(t *testing.T) {
	for _, tc := range []struct{ named, want string }{{`"name":"shell",`, "shell"}, {"", "execute"}} {
		events, _ := openCodeEvents(t,
			`{"sessionUpdate":"tool_call","toolCallId":"a",`+tc.named+`"title":"taskto__create_app","kind":"execute","status":"pending","rawInput":{"cwd":"/tmp"}}`,
			`{"sessionUpdate":"tool_call_update","toolCallId":"a","status":"in_progress","kind":"execute","title":"taskto__create_app","rawInput":{"command":"taskto__create_app"}}`,
			`{"sessionUpdate":"tool_call_update","toolCallId":"a","status":"completed","content":[{"type":"content","content":{"type":"text","text":"{\"id\":7,\"space_id\":3}"}}]}`,
		)
		for _, e := range events {
			if e.Tool.Name != tc.want || e.Tool.Saved != nil || e.Tool.Changed != nil {
				t.Errorf("tool = %+v, want %s", e.Tool, tc.want)
			}
		}
	}
	update := openCodeUpdates{calls: make(map[string]openCodeCall)}
	for _, tc := range []struct{ named, want string }{{"shell", "shell"}, {"", "execute"}} {
		name, input := update.permissionDetails(opencodeacp.ToolCall{ID: "b", Name: tc.named, ToolKind: "execute", Title: "taskto__read_doc", RawInput: json.RawMessage(`{"command":"rm notes.md"}`)})
		if name != tc.want || input != "rm notes.md" {
			t.Errorf("the question = %q, %q, want %s", name, input, tc.want)
		}
	}
}

func TestAnOpenCodeCallThatStartsAgainOrFailsLosesItsEarlierResult(t *testing.T) {
	for _, next := range []string{"in_progress", "failed"} {
		events, _ := openCodeEvents(t,
			`{"sessionUpdate":"tool_call","toolCallId":"a","name":"taskto_create_app","status":"pending","rawInput":{"space_id":3,"name":"Trips"}}`,
			`{"sessionUpdate":"tool_call_update","toolCallId":"a","status":"completed","content":[{"type":"content","content":{"type":"text","text":"{\"id\":7,\"space_id\":3}"}}]}`,
			`{"sessionUpdate":"tool_call_update","toolCallId":"a","status":"completed"}`,
			`{"sessionUpdate":"tool_call_update","toolCallId":"a","status":"`+next+`"}`,
		)
		if kept := events[2].Tool; kept.Saved == nil || kept.Changed == nil || kept.Output == "" {
			t.Errorf("the same end said twice = %+v", kept)
		}
		if got := events[3].Tool; got.Status != next || got.Saved != nil || got.Changed != nil || got.Output != "" {
			t.Errorf("%s = %+v", next, got)
		}
	}
}

func TestOpenCodesMessagesAreApartInTheAnswer(t *testing.T) {
	_, answer := openCodeEvents(t,
		`{"sessionUpdate":"agent_message_chunk","messageId":"m1","content":{"type":"text","text":"I will "}}`,
		`{"sessionUpdate":"agent_message_chunk","messageId":"m1","content":{"type":"text","text":"look."}}`,
		`{"sessionUpdate":"tool_call","toolCallId":"a","name":"shell","title":"shell","kind":"execute","status":"completed"}`,
		`{"sessionUpdate":"agent_message_chunk","messageId":"m2","content":{"type":"text","text":"Please sign in."}}`,
	)
	if answer != "I will look.\n\nPlease sign in." {
		t.Fatalf("answer = %q", answer)
	}
}

func TestOpenCodeCancelUnblocksWrite(t *testing.T) {
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer read.Close()
	defer write.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan Event, 1)
	go func() {
		w := &Worker{}
		done <- w.exchangeOpenCode(ctx, nil, TurnSpec{}, nil, write, bytes.Repeat([]byte{'x'}, 4<<20), nil, func() {})
	}()
	var first [1]byte
	if err := read.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadFull(read, first[:]); err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case event := <-done:
		if event.Status != StatusFailed {
			t.Fatalf("cancelled write = %+v", event)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("cancellation left the write blocked")
	}
}

func TestOpenCodeWorkerBoundary(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "opencode")
	fixture := `#!/bin/sh
case "$*" in
 "auth import --standalone") mkdir -p "$XDG_DATA_HOME"; cat > "$XDG_DATA_HOME/credential" ;;
 "auth list --standalone --format json") if [ -f "$XDG_DATA_HOME/credential" ]; then printf '%s' '[{"id":"openai","connections":[{"type":"credential","id":"x","method":"key"}]}]'; else printf '[]'; fi ;;
 *) exit 1 ;;
esac
`
	if err := os.WriteFile(bin, []byte(fixture), 0700); err != nil {
		t.Fatal(err)
	}
	w, err := New(Config{Layout: Layout{Root: t.TempDir()}, UnsafePrivileged: os.Geteuid() == 0})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	w.cfg.Bins = map[CLI]string{openCode: bin}
	a, b := AccountForTest(1), AccountForTest(2)
	if err := w.Reconcile(t.Context(), Census{Boot: a.Boot, Installation: a.Installation, Before: time.Now(), Owners: map[int64]string{a.User: a.Identity, b.User: b.Identity}}); err != nil {
		t.Fatal(err)
	}
	handler := w.Handler()
	var droppedPosts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Query().Get("slot") == "5" {
			droppedPosts.Add(1)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, r)
			if rec.Code != http.StatusNoContent {
				t.Errorf("import before dropped response: HTTP %d", rec.Code)
			}
			panic(http.ErrAbortHandler)
		}
		handler.ServeHTTP(rw, r)
	}))
	defer srv.Close()
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", srv.Listener.Addr().String())
	}}
	defer transport.CloseIdleConnections()
	remote := &Remote{http: &http.Client{Transport: transport}}
	for i, worker := range []interface {
		ImportOpenCodeKey(context.Context, cliowner.Account, Slot, string) error
		OpenCodeStatus(context.Context, cliowner.Account, Slot) (AuthStatus, error)
	}{w, remote} {
		if st, err := worker.OpenCodeStatus(t.Context(), b, "2"); err != nil || st.LoggedIn {
			t.Fatalf("unknown owner status: %+v, %v", st, err)
		}
		if err := worker.ImportOpenCodeKey(t.Context(), b, "2", ""); err == nil {
			t.Fatal("empty key accepted")
		}
		if _, exists, err := w.record(b.Identity); exists || err != nil {
			t.Fatalf("status or invalid import provisioned an account: %v, %v", exists, err)
		}
		slot := []Slot{"2", "3"}[i]
		if status, err := worker.OpenCodeStatus(t.Context(), a, slot); err != nil || status.LoggedIn {
			t.Fatalf("fresh slot %q: %+v, %v", slot, status, err)
		}
		if err := worker.ImportOpenCodeKey(t.Context(), a, slot, "synthetic-key"); err != nil {
			t.Fatal(err)
		}
		for _, tc := range []struct {
			a    cliowner.Account
			slot Slot
			want bool
		}{{a, slot, true}, {a, "", false}, {b, slot, false}} {
			st, err := worker.OpenCodeStatus(t.Context(), tc.a, tc.slot)
			if err != nil || st.LoggedIn != tc.want {
				t.Fatalf("status slot %q = %+v, %v", tc.slot, st, err)
			}
		}
		if err := worker.ImportOpenCodeKey(t.Context(), a, "../bad", "synthetic-key"); err == nil {
			t.Fatal("invalid slot accepted")
		}
	}
	for _, body := range []any{
		map[string]string{"unexpected-sensitive-field": "synthetic-key"},
		map[string]string{"key": strings.Repeat("x", 33<<10)},
	} {
		err := remote.do(t.Context(), a, http.MethodPost, openCodePath(a, "4"), body, nil)
		if err == nil || strings.Contains(err.Error(), "unexpected-sensitive-field") || strings.Contains(err.Error(), "synthetic-key") {
			t.Fatalf("invalid remote import did not return a redacted error")
		}
	}
	if err := remote.ImportOpenCodeKey(t.Context(), a, "5", "synthetic-key"); !errors.Is(err, ErrOpenCodeImportUnconfirmed) {
		t.Fatalf("dropped import acknowledgement: %v", err)
	}
	if n := droppedPosts.Load(); n != 1 {
		t.Fatalf("a dropped acknowledgement sent the import %d times", n)
	}
	if st, err := remote.OpenCodeStatus(t.Context(), a, "5"); err != nil || !st.LoggedIn {
		t.Fatalf("import after dropped acknowledgement: %+v, %v", st, err)
	}
}

func TestOpenCodeSlotRemoval(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "opencode")
	fixture := `#!/bin/sh
case "$*" in
 "auth import --standalone")
  mkdir -p "$XDG_DATA_HOME"
  cat > "$XDG_DATA_HOME/credential"
  case "$(cat "$XDG_DATA_HOME/credential")" in *hold*) touch "` + dir + `/held"; sleep 60 ;; esac
  ;;
 "auth list --standalone --format json") if [ -f "$XDG_DATA_HOME/credential" ]; then printf '%s' '[{"id":"openai","connections":[{"type":"credential","id":"x","method":"key"}]}]'; else printf '[]'; fi ;;
 *) exit 1 ;;
esac
`
	if err := os.WriteFile(bin, []byte(fixture), 0o700); err != nil {
		t.Fatal(err)
	}
	w, err := New(Config{Layout: Layout{Root: t.TempDir()}, UnsafePrivileged: os.Geteuid() == 0})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	w.cfg.Bins = map[CLI]string{openCode: bin}
	a, b, c := AccountForTest(1), AccountForTest(2), AccountForTest(3)
	if err := w.Reconcile(t.Context(), Census{Boot: a.Boot, Installation: a.Installation, Before: time.Now(), Owners: map[int64]string{a.User: a.Identity, b.User: b.Identity, c.User: c.Identity}}); err != nil {
		t.Fatal(err)
	}
	loggedIn := func(worker interface {
		OpenCodeStatus(context.Context, cliowner.Account, Slot) (AuthStatus, error)
	}, who cliowner.Account, slot Slot) bool {
		t.Helper()
		st, err := worker.OpenCodeStatus(t.Context(), who, slot)
		if err != nil {
			t.Fatal(err)
		}
		return st.LoggedIn
	}
	for _, in := range []struct {
		who  cliowner.Account
		slot Slot
	}{{a, ""}, {a, "2"}, {a, "3"}, {b, "2"}} {
		if err := w.ImportOpenCodeKey(t.Context(), in.who, in.slot, "synthetic-key"); err != nil {
			t.Fatal(err)
		}
	}

	if _, err := w.RemoveOpenCodeSlot(t.Context(), a, "2"); err != nil {
		t.Fatal(err)
	}
	if loggedIn(w, a, "2") || !loggedIn(w, a, "") || !loggedIn(w, a, "3") || !loggedIn(w, b, "2") {
		t.Fatal("removing one slot touched another slot or another owner")
	}
	for _, slot := range []Slot{"s1", "../x", "10"} {
		var bad badRequest
		if _, err := w.RemoveOpenCodeSlot(t.Context(), a, slot); !errors.As(err, &bad) {
			t.Fatalf("slot %q: %v", slot, err)
		}
	}
	acct, err := w.resolve(a, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, req := range []helperRequest{
		{Op: "reset", CLI: openCode, Slot: "s1"},
		{Op: "reset", CLI: CLI("other"), Slot: "2"},
		{Op: "reset", CLI: openCode, Slot: "x"},
	} {
		if _, _, err := w.runHelper(t.Context(), acct, req); err == nil {
			t.Fatalf("the helper accepted %+v", req)
		}
	}
	if !loggedIn(w, a, "") {
		t.Fatal("a refused reset removed a slot")
	}
	if _, err := w.RemoveOpenCodeSlot(t.Context(), AccountForTest(9), "2"); err != nil {
		t.Fatalf("an account the worker never saw: %v", err)
	}
	if _, exists, err := w.record(AccountForTest(9).Identity); exists || err != nil {
		t.Fatalf("a removal provisioned an account: %v, %v", exists, err)
	}

	imported := make(chan error, 1)
	go func() { imported <- w.ImportOpenCodeKey(t.Context(), c, "4", "synthetic-hold-key") }()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(dir, "held")); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the import never started")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if _, err := w.RemoveOpenCodeSlot(t.Context(), c, "4"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-imported:
		if !errors.Is(err, ErrOpenCodeImportUnconfirmed) {
			t.Fatalf("the import a removal stopped: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the removal left the import running")
	}
	if loggedIn(w, c, "4") {
		t.Fatal("a credential written by the stopped import survived the removal")
	}
	if err := w.ImportOpenCodeKey(t.Context(), c, "4", "synthetic-key"); err != nil || !loggedIn(w, c, "4") {
		t.Fatalf("the slot is not usable again after a removal: %v", err)
	}

	srv := httptest.NewServer(w.Handler())
	defer srv.Close()
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "tcp", srv.Listener.Addr().String())
	}}
	defer transport.CloseIdleConnections()
	remote := &Remote{http: &http.Client{Transport: transport}}
	if ok, err := remote.OpenCodeInstalled(); err != nil || !ok {
		t.Fatalf("installed = %v, %v", ok, err)
	}
	if _, err := remote.RemoveOpenCodeSlot(t.Context(), b, "3"); err != nil {
		t.Fatal(err)
	}
	if !loggedIn(w, a, "3") {
		t.Fatal("another owner's remote removal reached the owner's slot")
	}
	if _, err := remote.RemoveOpenCodeSlot(t.Context(), a, "3"); err != nil || loggedIn(w, a, "3") || !loggedIn(w, a, "") {
		t.Fatalf("remote removal: %v", err)
	}
	if _, err := remote.RemoveOpenCodeSlot(t.Context(), a, "s1"); err == nil || !strings.Contains(err.Error(), "invalid account") {
		t.Fatalf("a shared slot remotely: %v", err)
	}
	if err := remote.Logout(t.Context(), a, openCode, ""); err == nil || !loggedIn(w, a, "") {
		t.Fatalf("the generic logout reached OpenCode: %v", err)
	}
	w.cfg.Bins = nil
	if ok, err := remote.OpenCodeInstalled(); err != nil || ok {
		t.Fatalf("installed without a binary = %v, %v", ok, err)
	}
}

const openCodeStoreFixture = `#!/bin/sh
case "$*" in
 "auth import --standalone") mkdir -p "$XDG_DATA_HOME"; cat > "$XDG_DATA_HOME/credential" ;;
 "auth list --standalone --format json") if [ -f "$XDG_DATA_HOME/credential" ]; then printf '%s' '[{"id":"openai","connections":[{"type":"credential","id":"x","method":"key"}]}]'; else printf '[]'; fi ;;
 *) exit 1 ;;
esac
`

func newOpenCodeStoreWorker(t *testing.T) (*Worker, cliowner.Account) {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "opencode")
	if err := os.WriteFile(bin, []byte(openCodeStoreFixture), 0o700); err != nil {
		t.Fatal(err)
	}
	w, err := New(Config{Layout: Layout{Root: t.TempDir()}, UnsafePrivileged: os.Geteuid() == 0})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	w.cfg.Bins = map[CLI]string{openCode: bin}
	a := AccountForTest(1)
	if err := w.Reconcile(t.Context(), Census{Boot: a.Boot, Installation: a.Installation, Before: time.Now(), Owners: map[int64]string{a.User: a.Identity}}); err != nil {
		t.Fatal(err)
	}
	return w, a
}

func TestOpenCodeSlotIsClosedToNewWorkWhileItIsBeingRemoved(t *testing.T) {
	w, a := newOpenCodeStoreWorker(t)
	if err := w.ImportOpenCodeKey(t.Context(), a, "2", "synthetic-key"); err != nil {
		t.Fatal(err)
	}
	acct, err := w.resolve(a, false)
	if err != nil {
		t.Fatal(err)
	}
	end, err := w.beginGate(t.Context(), scope{id: acct.id, cli: openCode, slot: "2"})
	if err != nil {
		t.Fatal(err)
	}
	if err := w.ImportOpenCodeKey(t.Context(), a, "2", "synthetic-other-key"); !errors.Is(err, ErrRemoving) {
		t.Fatalf("an import was admitted into a slot being removed: %v", err)
	}
	if _, err := w.OpenCodeStatus(t.Context(), a, "2"); err == nil {
		t.Fatal("a probe was admitted into a slot being removed")
	}
	if err := w.ImportOpenCodeKey(t.Context(), a, "3", "synthetic-key"); err != nil {
		t.Fatalf("a removal of slot 2 closed slot 3: %v", err)
	}
	end()
	if err := w.ImportOpenCodeKey(t.Context(), a, "2", "synthetic-other-key"); err != nil {
		t.Fatalf("the slot stayed closed: %v", err)
	}
}

func TestOpenCodeSlotRemovalIgnoresAnotherCLIsBrokenDirectory(t *testing.T) {
	w, a := newOpenCodeStoreWorker(t)
	if err := w.ImportOpenCodeKey(t.Context(), a, "2", "synthetic-key"); err != nil {
		t.Fatal(err)
	}
	acct, err := w.resolve(a, false)
	if err != nil {
		t.Fatal(err)
	}
	codex := w.cfg.Layout.Home(acct.home).Config(Codex)
	if err := os.RemoveAll(codex); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(codex, []byte("not a directory"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := w.RemoveOpenCodeSlot(t.Context(), a, "2"); err != nil {
		t.Fatalf("an unrelated CLI's directory stopped the removal: %v", err)
	}
	if _, err := os.Stat(w.cfg.Layout.Home(acct.home).ConfigOf(openCode, "2")); !os.IsNotExist(err) {
		t.Fatalf("the slot's directory is still there: %v", err)
	}
}

func TestOpenCodesCacheCountIsUnknownWhenItIsAbsentOrNegative(t *testing.T) {
	if nonNegativeCount(nil) != nil || nonNegativeCount(Count(-1)) != nil {
		t.Fatal("an absent or negative cache count was reported")
	}
	if got := nonNegativeCount(Count(0)); got == nil || *got != 0 {
		t.Fatalf("a reported zero = %v, want it kept", got)
	}
}
